package thumbs

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/reelay/server/internal/db"
	"github.com/reelay/server/internal/storage"
)

type Job struct {
	MediaID     string
	UserID      string
	OrigRelPath string
	MimeType    string
	Store       *storage.Store
}

// Generator creates lightweight JPEG preview thumbnails strictly as separate cached files.
// Original files are opened read-only and NEVER modified or re-encoded.
type Generator struct {
	db         *db.DB
	maxDim     int
	workers    int
	ffmpegPath string

	queue chan Job
	wg    sync.WaitGroup
	ctx   context.Context
	stop  context.CancelFunc
}

func New(database *db.DB, workers, maxDim int) *Generator {
	if workers < 1 {
		workers = 1
	}
	if maxDim < 128 {
		maxDim = 512
	}
	ffmpegPath, _ := exec.LookPath("ffmpeg")
	ctx, cancel := context.WithCancel(context.Background())
	return &Generator{
		db:         database,
		maxDim:     maxDim,
		workers:    workers,
		ffmpegPath: ffmpegPath,
		queue:      make(chan Job, 256),
		ctx:        ctx,
		stop:       cancel,
	}
}

func (g *Generator) Start() {
	if g.ffmpegPath == "" {
		slog.Info("ffmpeg not found on PATH; video/HEIC thumbnail generation will be skipped gracefully")
	}
	for i := 0; i < g.workers; i++ {
		g.wg.Add(1)
		go g.worker()
	}
}

func (g *Generator) Stop() {
	g.stop()
	close(g.queue)
	g.wg.Wait()
}

func (g *Generator) Enqueue(job Job) {
	select {
	case g.queue <- job:
	default:
		// Queue full; thumbnail can still be generated lazily when requested.
	}
}

func (g *Generator) worker() {
	defer g.wg.Done()
	for job := range g.queue {
		if g.ctx.Err() != nil {
			return
		}
		if _, err := g.Generate(g.ctx, job); err != nil {
			slog.Debug("thumbnail generation skipped", "media_id", job.MediaID, "mime", job.MimeType, "err", err)
		}
	}
}

// Generate creates the separate thumbnail file for job and stores its relative path in media_items.
func (g *Generator) Generate(ctx context.Context, job Job) (string, error) {
	if job.Store == nil {
		return "", errors.New("thumbnail job has no storage store")
	}
	origAbs, err := job.Store.ResolveStoredFile(job.Store.Originals, job.OrigRelPath)
	if err != nil {
		return "", err
	}
	thumbRel, thumbAbs, err := job.Store.ThumbRelAndAbs(job.UserID, job.MediaID)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(thumbAbs); err == nil {
		_, _ = g.db.SQL.ExecContext(ctx,
			"UPDATE media_items SET thumb_path = COALESCE(thumb_path, ?) WHERE id = ? AND user_id = ?",
			thumbRel, job.MediaID, job.UserID,
		)
		return thumbAbs, nil
	}

	tmpFile, err := os.CreateTemp(filepath.Dir(thumbAbs), ".thumb-*.tmp")
	if err != nil {
		return "", err
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer func() { _ = storage.RemoveIfExists(tmpPath) }()

	mimeLower := strings.ToLower(job.MimeType)
	var genErr error
	if strings.HasPrefix(mimeLower, "video/") {
		genErr = g.generateWithFFmpeg(ctx, origAbs, tmpPath, true)
	} else {
		genErr = g.generateGoImageThumb(origAbs, tmpPath)
		if genErr != nil && g.ffmpegPath != "" {
			genErr = g.generateWithFFmpeg(ctx, origAbs, tmpPath, false)
		}
	}
	if genErr != nil {
		return "", genErr
	}

	if err := os.Rename(tmpPath, thumbAbs); err != nil {
		if _, statErr := os.Stat(thumbAbs); statErr == nil {
			return thumbAbs, nil
		}
		return "", err
	}
	_ = os.Chmod(thumbAbs, 0o600)

	_, err = g.db.SQL.ExecContext(ctx,
		"UPDATE media_items SET thumb_path = ? WHERE id = ? AND user_id = ?",
		thumbRel, job.MediaID, job.UserID,
	)
	if err != nil {
		return "", err
	}
	return thumbAbs, nil
}

func (g *Generator) generateGoImageThumb(origAbs, tmpOut string) error {
	f, err := os.Open(origAbs)
	if err != nil {
		return err
	}
	defer f.Close()

	// Guard against decompression bombs by checking dimensions before full decode.
	cfg, format, err := image.DecodeConfig(f)
	if err != nil {
		return err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 80_000_000 {
		return fmt.Errorf("image dimensions out of safe bounds: %dx%d", cfg.Width, cfg.Height)
	}

	orientation := 1
	if format == "jpeg" {
		if _, err := f.Seek(0, io.SeekStart); err == nil {
			orientation = readJPEGOrientation(f)
		}
	}

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	src, _, err := image.Decode(f)
	if err != nil {
		return err
	}

	src = applyOrientation(src, orientation)
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dw, dh := fitWithin(sw, sh, g.maxDim)

	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	draw.BiLinear.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)

	out, err := os.OpenFile(tmpOut, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := jpeg.Encode(out, dst, &jpeg.Options{Quality: 82}); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func (g *Generator) generateWithFFmpeg(ctx context.Context, origAbs, tmpOut string, isVideo bool) error {
	if g.ffmpegPath == "" {
		return errors.New("ffmpeg unavailable")
	}
	tctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	// Never use a shell; pass clean fixed arguments reading original strictly read-only.
	// -nostdin prevents hang, -y overwrites only our own tmpOut path.
	scaleExpr := fmt.Sprintf("scale='min(%d,iw)':-2", g.maxDim)
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error"}
	if isVideo {
		args = append(args, "-ss", "0.5")
	}
	args = append(args,
		"-i", filepath.Clean(origAbs),
		"-frames:v", "1",
		"-vf", scaleExpr,
		"-q:v", "4",
		"-f", "image2",
		"-y", filepath.Clean(tmpOut),
	)
	cmd := exec.CommandContext(tctx, g.ffmpegPath, args...)
	if err := cmd.Run(); err != nil && isVideo {
		// Retry at frame 0 for very short videos (<0.5s).
		retryArgs := []string{
			"-nostdin", "-hide_banner", "-loglevel", "error",
			"-i", filepath.Clean(origAbs),
			"-frames:v", "1",
			"-vf", scaleExpr,
			"-q:v", "4",
			"-f", "image2",
			"-y", filepath.Clean(tmpOut),
		}
		if err2 := exec.CommandContext(tctx, g.ffmpegPath, retryArgs...).Run(); err2 != nil {
			return err2
		}
	} else if err != nil {
		return err
	}
	info, err := os.Stat(tmpOut)
	if err != nil || info.Size() == 0 {
		return errors.New("ffmpeg produced empty thumbnail")
	}
	return nil
}

func fitWithin(w, h, maxDim int) (int, int) {
	if w <= maxDim && h <= maxDim {
		return w, h
	}
	if w >= h {
		nh := h * maxDim / w
		if nh < 1 {
			nh = 1
		}
		return maxDim, nh
	}
	nw := w * maxDim / h
	if nw < 1 {
		nw = 1
	}
	return nw, maxDim
}

// readJPEGOrientation extracts the EXIF orientation tag (0x0112) from a JPEG stream strictly read-only.
func readJPEGOrientation(r io.Reader) int {
	// Cap read to first 128 KiB where EXIF APP1 lives.
	buf, err := io.ReadAll(io.LimitReader(r, 128*1024))
	if err != nil || len(buf) < 4 || buf[0] != 0xFF || buf[1] != 0xD8 {
		return 1
	}
	pos := 2
	for pos+4 <= len(buf) {
		if buf[pos] != 0xFF {
			return 1
		}
		marker := buf[pos+1]
		pos += 2
		if marker == 0xDA || marker == 0xD9 { // SOS or EOI
			return 1
		}
		segLen := int(binary.BigEndian.Uint16(buf[pos : pos+2]))
		if segLen < 2 || pos+segLen > len(buf) {
			return 1
		}
		if marker == 0xE1 && segLen >= 14 && bytes.HasPrefix(buf[pos+2:], []byte("Exif\x00\x00")) {
			tiff := buf[pos+8 : pos+segLen]
			return parseTIFFOrientation(tiff)
		}
		pos += segLen
	}
	return 1
}

func parseTIFFOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch string(tiff[0:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	if bo.Uint16(tiff[2:4]) != 0x002A {
		return 1
	}
	ifdOff := int(bo.Uint32(tiff[4:8]))
	if ifdOff < 8 || ifdOff+2 > len(tiff) {
		return 1
	}
	entries := int(bo.Uint16(tiff[ifdOff : ifdOff+2]))
	off := ifdOff + 2
	for i := 0; i < entries && off+12 <= len(tiff); i++ {
		tag := bo.Uint16(tiff[off : off+2])
		if tag == 0x0112 {
			val := int(bo.Uint16(tiff[off+8 : off+10]))
			if val >= 1 && val <= 8 {
				return val
			}
			return 1
		}
		off += 12
	}
	return 1
}

func applyOrientation(src image.Image, orientation int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	switch orientation {
	case 3: // 180 deg
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(w-1-x, h-1-y, src.At(b.Min.X+x, b.Min.Y+y))
			}
		}
		return dst
	case 6: // 90 deg CW
		dst := image.NewRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(h-1-y, x, src.At(b.Min.X+x, b.Min.Y+y))
			}
		}
		return dst
	case 8: // 270 deg CW
		dst := image.NewRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(y, w-1-x, src.At(b.Min.X+x, b.Min.Y+y))
			}
		}
		return dst
	case 2: // flip H
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(w-1-x, y, src.At(b.Min.X+x, b.Min.Y+y))
			}
		}
		return dst
	default:
		return src
	}
}
