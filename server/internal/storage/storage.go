package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/reelay/server/internal/scrypto"
)

var allowedExtensions = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true,
	".heic": true, ".heif": true, ".avif": true, ".bmp": true,
	".tif": true, ".tiff": true, ".dng": true, ".raw": true,
	".cr2": true, ".cr3": true, ".nef": true, ".arw": true, ".orf": true,
	".mp4": true, ".mov": true, ".m4v": true, ".mkv": true, ".webm": true,
	".3gp": true, ".3g2": true, ".avi": true, ".mts": true, ".m2ts": true,
}

var mimeToExt = map[string]string{
	"image/jpeg":        ".jpg",
	"image/png":         ".png",
	"image/gif":         ".gif",
	"image/webp":        ".webp",
	"image/heic":        ".heic",
	"image/heif":        ".heif",
	"image/avif":        ".avif",
	"image/bmp":         ".bmp",
	"image/tiff":        ".tiff",
	"image/x-adobe-dng": ".dng",
	"video/mp4":         ".mp4",
	"video/quicktime":   ".mov",
	"video/x-m4v":       ".m4v",
	"video/x-matroska":  ".mkv",
	"video/webm":        ".webm",
	"video/3gpp":        ".3gp",
	"video/3gpp2":       ".3g2",
	"video/x-msvideo":   ".avi",
	"video/mp2t":        ".mts",
}

type Store struct {
	Root      string
	TmpDir    string
	Originals string
	Thumbs    string
}

func New(root string) (*Store, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("abs storage root: %w", err)
	}
	s := newStorePaths(absRoot)
	for _, d := range []string{s.Root, s.TmpDir, s.Originals, s.Thumbs} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, fmt.Errorf("create storage dir %s: %w", d, err)
		}
	}
	return s, nil
}

// Open returns a Store for an already-initialized storage root without creating directories.
func Open(root string) (*Store, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("abs storage root: %w", err)
	}
	s := newStorePaths(absRoot)
	for _, d := range []string{s.Root, s.TmpDir, s.Originals, s.Thumbs} {
		info, err := os.Stat(d)
		if err != nil {
			return nil, fmt.Errorf("storage dir %s unavailable: %w", d, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("storage path %s is not a directory", d)
		}
	}
	return s, nil
}

func newStorePaths(absRoot string) *Store {
	absRoot = filepath.Clean(absRoot)
	return &Store{
		Root:      absRoot,
		TmpDir:    filepath.Join(absRoot, "tmp"),
		Originals: filepath.Join(absRoot, "originals"),
		Thumbs:    filepath.Join(absRoot, "thumbs"),
	}
}

// SafeJoin resolves relParts strictly inside baseDir, rejecting path traversal and absolute inputs.
func SafeJoin(baseDir string, relParts ...string) (string, error) {
	cleanBase := filepath.Clean(baseDir)
	for _, p := range relParts {
		if p == "" || filepath.IsAbs(p) || strings.ContainsRune(p, '\x00') || strings.Contains(p, "..") {
			return "", fmt.Errorf("invalid path component %q", p)
		}
		if strings.ContainsAny(p, `/\`) {
			return "", fmt.Errorf("path component contains separator %q", p)
		}
	}
	joined := filepath.Clean(filepath.Join(append([]string{cleanBase}, relParts...)...))
	rel, err := filepath.Rel(cleanBase, joined)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", errors.New("resolved path escapes base directory")
	}
	return joined, nil
}

// ResolveStoredFile verifies an existing stored relative path stays strictly inside baseDir.
func (s *Store) ResolveStoredFile(baseDir, relPath string) (string, error) {
	if relPath == "" || filepath.IsAbs(relPath) || strings.ContainsRune(relPath, '\x00') {
		return "", errors.New("invalid stored path")
	}
	cleanBase := filepath.Clean(baseDir)
	joined := filepath.Clean(filepath.Join(cleanBase, filepath.FromSlash(relPath)))
	rel, err := filepath.Rel(cleanBase, joined)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", errors.New("stored path escapes base directory")
	}
	return joined, nil
}

func (s *Store) TempPartPath(uploadID string) (string, error) {
	if !scrypto.IsValidUUID(uploadID) {
		return "", errors.New("invalid upload id")
	}
	return SafeJoin(s.TmpDir, uploadID+".part")
}

func (s *Store) CreateTempFile(uploadID string) (string, error) {
	p, err := s.TempPartPath(uploadID)
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", fmt.Errorf("create temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(p)
		return "", err
	}
	return p, nil
}

func (s *Store) OriginalRelAndAbs(userID, mediaID, originalFilename, mimeType string) (relSlash string, absPath string, err error) {
	if !scrypto.IsValidUUID(userID) || !scrypto.IsValidUUID(mediaID) {
		return "", "", errors.New("invalid user or media uuid")
	}
	ext := SafeExt(originalFilename, mimeType)
	filename := mediaID + ext
	userDir, err := SafeJoin(s.Originals, userID)
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(userDir, 0o700); err != nil {
		return "", "", fmt.Errorf("create user originals dir: %w", err)
	}
	absPath, err = SafeJoin(userDir, filename)
	if err != nil {
		return "", "", err
	}
	relSlash = userID + "/" + filename
	return relSlash, absPath, nil
}

func (s *Store) ThumbRelAndAbs(userID, mediaID string) (relSlash string, absPath string, err error) {
	if !scrypto.IsValidUUID(userID) || !scrypto.IsValidUUID(mediaID) {
		return "", "", errors.New("invalid user or media uuid")
	}
	userDir, err := SafeJoin(s.Thumbs, userID)
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(userDir, 0o700); err != nil {
		return "", "", fmt.Errorf("create user thumbs dir: %w", err)
	}
	filename := mediaID + ".jpg"
	absPath, err = SafeJoin(userDir, filename)
	if err != nil {
		return "", "", err
	}
	relSlash = userID + "/" + filename
	return relSlash, absPath, nil
}

func (s *Store) RemoveUserDirs(userID string) {
	if !scrypto.IsValidUUID(userID) {
		return
	}
	if p, err := SafeJoin(s.Originals, userID); err == nil {
		_ = os.RemoveAll(p)
	}
	if p, err := SafeJoin(s.Thumbs, userID); err == nil {
		_ = os.RemoveAll(p)
	}
}

func SafeExt(filename, mimeType string) string {
	ext := strings.ToLower(filepath.Ext(filepath.Base(filename)))
	if allowedExtensions[ext] {
		return ext
	}
	mt, _, _ := mime.ParseMediaType(mimeType)
	mt = strings.ToLower(strings.TrimSpace(mt))
	if mapped, ok := mimeToExt[mt]; ok {
		return mapped
	}
	if strings.HasPrefix(mt, "video/") {
		return ".mp4"
	}
	return ".bin"
}

func SanitizeFilename(raw string) string {
	base := filepath.Base(strings.ReplaceAll(raw, "\\", "/"))
	base = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || r == '"' || r == '/' || r == '\\' || r == ';' {
			return '_'
		}
		return r
	}, base)
	base = strings.TrimSpace(base)
	if base == "" || base == "." || base == ".." {
		return "media"
	}
	if len(base) > 180 {
		ext := filepath.Ext(base)
		if len(ext) > 12 {
			ext = ""
		}
		base = base[:180-len(ext)] + ext
	}
	return base
}

func ComputeFileSHA256(path string) (hexSum string, size int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// AtomicMove moves src to dst using os.Rename, falling back to copy+fsync+remove across filesystems.
func AtomicMove(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		_ = os.Chmod(dst, 0o600)
		return nil
	} else if !errors.Is(err, syscall.EXDEV) {
		return err
	}

	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return err
	}
	_ = in.Close()
	return os.Remove(src)
}

// CopyFileAtomic copies src to dst via a temporary file in dst's directory, syncs
// it, preserves the source mtime, and atomically replaces dst. The source remains.
func CopyFileAtomic(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := io.Copy(tmp, in); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chtimes(tmpPath, info.ModTime(), info.ModTime()); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func RemoveIfExists(path string) error {
	if path == "" {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Store) CleanupOrphanedTempFiles(maxAge time.Duration) (int, error) {
	entries, err := os.ReadDir(s.TmpDir)
	if err != nil {
		return 0, err
	}
	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".part") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			p, err := SafeJoin(s.TmpDir, entry.Name())
			if err != nil {
				continue
			}
			if err := RemoveIfExists(p); err == nil {
				removed++
			}
		}
	}
	return removed, nil
}

type DiskStats struct {
	TotalBytes uint64 `json:"total_bytes"`
	FreeBytes  uint64 `json:"free_bytes"`
	AvailBytes uint64 `json:"avail_bytes"`
}

func (s *Store) DiskStats() DiskStats {
	var st syscall.Statfs_t
	if err := syscall.Statfs(s.Root, &st); err != nil {
		return DiskStats{}
	}
	bsize := uint64(st.Bsize)
	return DiskStats{
		TotalBytes: st.Blocks * bsize,
		FreeBytes:  st.Bfree * bsize,
		AvailBytes: st.Bavail * bsize,
	}
}
