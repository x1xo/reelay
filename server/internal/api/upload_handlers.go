package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/reelay/server/internal/audit"
	"github.com/reelay/server/internal/auth"
	"github.com/reelay/server/internal/config"
	"github.com/reelay/server/internal/db"
	"github.com/reelay/server/internal/scrypto"
	"github.com/reelay/server/internal/storage"
	"github.com/reelay/server/internal/thumbs"
)

type uploadMetadata struct {
	RelativePath      string `json:"relative_path,omitempty"`
	BucketDisplayName string `json:"bucket_display_name,omitempty"`
	DateTakenMs       *int64 `json:"date_taken_ms,omitempty"`
	DateAddedSec      *int64 `json:"date_added_s,omitempty"`
	DateModifiedSec   *int64 `json:"date_modified_s,omitempty"`
	Width             *int   `json:"width,omitempty"`
	Height            *int   `json:"height,omitempty"`
	Orientation       *int   `json:"orientation,omitempty"`
	DurationMs        *int64 `json:"duration_ms,omitempty"`
}

func (s *Server) handleCreateUpload(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())

	var req struct {
		ExpectedSize     int64          `json:"expected_size"`
		ExpectedSHA256   string         `json:"expected_sha256"`
		ChunkSize        int64          `json:"chunk_size"`
		OriginalFilename string         `json:"original_filename"`
		MimeType         string         `json:"mime_type"`
		Metadata         uploadMetadata `json:"metadata"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid json payload")
		return
	}

	req.ExpectedSHA256 = strings.ToLower(strings.TrimSpace(req.ExpectedSHA256))
	if !scrypto.IsValidSHA256Hex(req.ExpectedSHA256) {
		writeError(w, http.StatusBadRequest, "invalid_sha256", "expected_sha256 must be 64 lowercase hex characters")
		return
	}
	if req.ExpectedSize < 0 {
		writeError(w, http.StatusBadRequest, "invalid_size", "expected_size must be non-negative")
		return
	}

	mimeLower := strings.ToLower(strings.TrimSpace(req.MimeType))
	if !strings.HasPrefix(mimeLower, "image/") && !strings.HasPrefix(mimeLower, "video/") {
		writeError(w, http.StatusBadRequest, "unsupported_media_type", "only image/* and video/* uploads are permitted")
		return
	}

	chunkSize := req.ChunkSize
	if chunkSize <= 0 {
		chunkSize = s.cfg.DefaultChunkSize
	}
	if chunkSize < config.MinChunkSize {
		chunkSize = config.MinChunkSize
	}
	if chunkSize > s.cfg.MaxChunkSize {
		chunkSize = s.cfg.MaxChunkSize
	}

	safeName := storage.SanitizeFilename(req.OriginalFilename)
	metaBytes, err := json.Marshal(req.Metadata)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_metadata", "failed to serialize metadata")
		return
	}
	if len(metaBytes) > 16*1024 {
		writeError(w, http.StatusBadRequest, "invalid_metadata", "metadata too large")
		return
	}

	// Safe per-user deduplication before creating temp files.
	if existing, found, err := s.getMediaBySHA256(r.Context(), p.UserID, req.ExpectedSHA256); err == nil && found {
		status := "duplicate"
		if existing.TrashedAt != nil {
			status = "duplicate_trashed"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status": status,
			"media":  existing,
		})
		return
	}

	// Quota check inside serialized transaction.
	uploadID := scrypto.NewUUID()
	now := time.Now().UTC()
	nowStr := db.FormatTimeUTC(now)
	expStr := db.FormatTimeUTC(now.Add(s.cfg.UploadSessionTTL))
	tempRelName := uploadID + ".part"

	// Pick a mount and reserve the temp file while holding storageMu so a
	// concurrent transfer/remove cannot start on the same mount.
	s.storageMu.Lock()
	targetMount, targetStore, chooseErr := s.chooseUploadMountLocked(r.Context(), req.ExpectedSize)
	if chooseErr != nil {
		s.storageMu.Unlock()
		switch {
		case errors.Is(chooseErr, errNoStorageMount):
			writeError(w, http.StatusInsufficientStorage, "no_storage_mount", "no enabled online storage mount is configured; add one in the Admin Console")
		case errors.Is(chooseErr, errNoStorageSpace):
			writeError(w, http.StatusInsufficientStorage, "storage_space", "no storage mount has enough free space")
		default:
			writeError(w, http.StatusInternalServerError, "db_error", "failed to choose storage mount")
		}
		return
	}

	tempAbs, err := targetStore.CreateTempFile(uploadID)
	if err != nil {
		s.storageMu.Unlock()
		writeError(w, http.StatusInternalServerError, "storage_error", "failed to allocate upload buffer")
		return
	}

	quotaExceeded := false
	err = s.db.WithTx(r.Context(), func(tx *sql.Tx) error {
		var quota sql.NullInt64
		if err := tx.QueryRowContext(r.Context(), "SELECT storage_quota_bytes FROM users WHERE id = ?", p.UserID).Scan(&quota); err != nil {
			return err
		}
		if quota.Valid {
			var used, pending int64
			_ = tx.QueryRowContext(r.Context(), "SELECT COALESCE(SUM(size_bytes), 0) FROM media_items WHERE user_id = ?", p.UserID).Scan(&used)
			_ = tx.QueryRowContext(r.Context(), "SELECT COALESCE(SUM(expected_size), 0) FROM upload_sessions WHERE user_id = ? AND expires_at > ?", p.UserID, nowStr).Scan(&pending)
			if used+pending+req.ExpectedSize > quota.Int64 {
				quotaExceeded = true
				return nil
			}
		}

		_, err := tx.ExecContext(r.Context(), `
INSERT INTO upload_sessions (
	id, user_id, device_id, expected_size, received_offset, expected_sha256, chunk_size,
	mount_id, temp_path, original_filename, mime_type, original_metadata_json, expires_at, created_at, updated_at
) VALUES (?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			uploadID, p.UserID, p.DeviceID, req.ExpectedSize, req.ExpectedSHA256, chunkSize, targetMount.ID,
			tempRelName, safeName, mimeLower, string(metaBytes), expStr, nowStr, nowStr,
		)
		return err
	})
	s.storageMu.Unlock()
	if err != nil || quotaExceeded {
		_ = storage.RemoveIfExists(tempAbs)
		if quotaExceeded {
			writeError(w, http.StatusInsufficientStorage, "quota_exceeded", "storage quota exceeded")
			return
		}
		writeError(w, http.StatusInternalServerError, "db_error", "failed to create upload session")
		return
	}

	w.Header().Set("Upload-Offset", "0")
	writeJSON(w, http.StatusCreated, map[string]any{
		"status":          "created",
		"upload_id":       uploadID,
		"chunk_size":      chunkSize,
		"received_offset": 0,
		"expected_size":   req.ExpectedSize,
		"expires_at":      expStr,
	})
}

func (s *Server) handleGetUpload(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	uploadID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}

	var expectedSize, receivedOffset, chunkSize int64
	var expectedSHA, expiresAt string
	err := s.db.SQL.QueryRowContext(r.Context(), `
SELECT expected_size, received_offset, chunk_size, expected_sha256, expires_at
FROM upload_sessions WHERE id = ? AND user_id = ?`,
		uploadID, p.UserID,
	).Scan(&expectedSize, &receivedOffset, &chunkSize, &expectedSHA, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "upload session not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to read upload session")
		return
	}

	w.Header().Set("Upload-Offset", strconv.FormatInt(receivedOffset, 10))
	writeJSON(w, http.StatusOK, map[string]any{
		"upload_id":       uploadID,
		"expected_size":   expectedSize,
		"received_offset": receivedOffset,
		"chunk_size":      chunkSize,
		"expected_sha256": expectedSHA,
		"expires_at":      expiresAt,
	})
}

func (s *Server) handleUploadChunk(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	uploadID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}

	offsetHdr := strings.TrimSpace(r.Header.Get("Upload-Offset"))
	clientOffset, err := strconv.ParseInt(offsetHdr, 10, 64)
	if err != nil || clientOffset < 0 {
		writeError(w, http.StatusBadRequest, "invalid_offset", "Upload-Offset header is required")
		return
	}

	mu := s.getUploadLock(uploadID)
	mu.Lock()
	defer mu.Unlock()

	var expectedSize, receivedOffset, chunkSize int64
	var tempRel, expiresAt, mountID string
	err = s.db.SQL.QueryRowContext(r.Context(), `
SELECT expected_size, received_offset, chunk_size, temp_path, expires_at, mount_id
FROM upload_sessions WHERE id = ? AND user_id = ?`,
		uploadID, p.UserID,
	).Scan(&expectedSize, &receivedOffset, &chunkSize, &tempRel, &expiresAt, &mountID)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "upload session not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to load upload session")
		return
	}

	expTime, err := db.ParseTimeUTC(expiresAt)
	if err != nil || !expTime.After(time.Now().UTC()) {
		writeError(w, http.StatusGone, "upload_expired", "upload session expired")
		return
	}

	if clientOffset != receivedOffset {
		w.Header().Set("Upload-Offset", strconv.FormatInt(receivedOffset, 10))
		writeError(w, http.StatusConflict, "offset_mismatch", fmt.Sprintf("expected offset %d", receivedOffset))
		return
	}

	remaining := expectedSize - receivedOffset
	// Hard per-request cap keeps every request comfortably below Cloudflare Free's 100 MB limit.
	maxBody := s.cfg.MaxChunkSize
	if chunkSize > 0 && chunkSize < maxBody {
		maxBody = chunkSize
	}
	// Allow slight tolerance up to cfg.MaxChunkSize if client matches configured limit.
	maxAllowed := s.cfg.MaxChunkSize
	if maxAllowed < maxBody {
		maxAllowed = maxBody
	}
	if r.ContentLength > maxAllowed {
		writeError(w, http.StatusRequestEntityTooLarge, "chunk_too_large", "chunk exceeds maximum allowed size")
		return
	}
	if r.ContentLength > remaining {
		writeError(w, http.StatusBadRequest, "exceeds_expected_size", "chunk exceeds declared file size")
		return
	}

	targetStore, err := s.mountStoreByID(r.Context(), mountID)
	if err != nil {
		writeMountAccessError(w, err)
		return
	}
	tempAbs, err := targetStore.ResolveStoredFile(targetStore.TmpDir, tempRel)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "storage_error", "invalid temp file path")
		return
	}

	f, err := os.OpenFile(tempAbs, os.O_WRONLY, 0o600)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "storage_error", "upload temp file unavailable")
		return
	}
	defer f.Close()

	if _, err := f.Seek(receivedOffset, io.SeekStart); err != nil {
		writeError(w, http.StatusInternalServerError, "storage_error", "seek failed")
		return
	}

	// Stream raw bytes directly to disk with zero re-encoding and bounded body reader.
	limited := http.MaxBytesReader(w, r.Body, maxAllowed)
	written, copyErr := io.Copy(f, limited)
	if copyErr != nil {
		// Truncate back to last committed offset so retries stay exact and clean.
		_ = f.Truncate(receivedOffset)
		_ = f.Sync()
		var maxErr *http.MaxBytesError
		if errors.As(copyErr, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "chunk_too_large", "chunk exceeds maximum allowed size")
			return
		}
		writeError(w, http.StatusBadRequest, "upload_interrupted", "failed to read chunk stream")
		return
	}

	if written > remaining {
		_ = f.Truncate(receivedOffset)
		_ = f.Sync()
		writeError(w, http.StatusBadRequest, "exceeds_expected_size", "chunk exceeds declared file size")
		return
	}
	if err := f.Sync(); err != nil {
		writeError(w, http.StatusInternalServerError, "storage_error", "sync failed")
		return
	}

	newOffset := receivedOffset + written
	_, err = s.db.SQL.ExecContext(r.Context(),
		"UPDATE upload_sessions SET received_offset = ?, updated_at = ? WHERE id = ? AND user_id = ?",
		newOffset, db.NowUTC(), uploadID, p.UserID,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to update offset")
		return
	}

	w.Header().Set("Upload-Offset", strconv.FormatInt(newOffset, 10))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCompleteUpload(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	uploadID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}

	mu := s.getUploadLock(uploadID)
	mu.Lock()
	defer func() {
		mu.Unlock()
		s.releaseUploadLock(uploadID)
	}()

	var expectedSize, receivedOffset int64
	var expectedSHA, tempRel, origName, mimeType, metaJSON, expiresAt, mountID string
	err := s.db.SQL.QueryRowContext(r.Context(), `
SELECT expected_size, received_offset, expected_sha256, temp_path, original_filename, mime_type, original_metadata_json, expires_at, mount_id
FROM upload_sessions WHERE id = ? AND user_id = ?`,
		uploadID, p.UserID,
	).Scan(&expectedSize, &receivedOffset, &expectedSHA, &tempRel, &origName, &mimeType, &metaJSON, &expiresAt, &mountID)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "upload session not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to load upload session")
		return
	}

	expTime, err := db.ParseTimeUTC(expiresAt)
	if err != nil || !expTime.After(time.Now().UTC()) {
		writeError(w, http.StatusGone, "upload_expired", "upload session expired")
		return
	}
	if receivedOffset != expectedSize {
		writeError(w, http.StatusConflict, "incomplete_upload",
			fmt.Sprintf("upload incomplete: received %d of %d bytes", receivedOffset, expectedSize))
		return
	}

	targetStore, err := s.mountStoreByID(r.Context(), mountID)
	if err != nil {
		writeMountAccessError(w, err)
		return
	}
	tempAbs, err := targetStore.ResolveStoredFile(targetStore.TmpDir, tempRel)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "storage_error", "invalid temp file path")
		return
	}

	// Verify exact bit-for-bit SHA-256 of the assembled untouched bytes on disk.
	actualSHA, actualSize, err := storage.ComputeFileSHA256(tempAbs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "storage_error", "failed to read assembled upload")
		return
	}
	if actualSize != expectedSize || !scrypto.ConstantTimeHexEqual(actualSHA, expectedSHA) {
		_ = storage.RemoveIfExists(tempAbs)
		_, _ = s.db.SQL.ExecContext(r.Context(), "DELETE FROM upload_sessions WHERE id = ? AND user_id = ?", uploadID, p.UserID)
		_ = audit.Log(r.Context(), s.db.SQL, audit.Event{
			ActorUserID: p.UserID,
			Action:      "upload_checksum_mismatch",
			TargetType:  "upload_session",
			TargetID:    uploadID,
			Details:     map[string]any{"expected_size": expectedSize, "actual_size": actualSize},
			IPAddress:   auth.ClientIP(r),
			UserAgent:   r.UserAgent(),
		})
		writeError(w, http.StatusUnprocessableEntity, "checksum_mismatch", "sha256 verification failed; upload discarded")
		return
	}

	var meta uploadMetadata
	_ = json.Unmarshal([]byte(metaJSON), &meta)
	takenAt, clientModAt := extractTimestamps(meta)

	mediaID := scrypto.NewUUID()
	origRel, origAbs, err := targetStore.OriginalRelAndAbs(p.UserID, mediaID, origName, mimeType)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "storage_error", "failed to prepare destination")
		return
	}

	if err := storage.AtomicMove(tempAbs, origAbs); err != nil {
		writeError(w, http.StatusInternalServerError, "storage_error", "failed to commit original file")
		return
	}

	// Preserve original capture/modified mtime on filesystem without touching file bytes!
	if takenAt != nil {
		if t, err := db.ParseTimeUTC(*takenAt); err == nil {
			_ = os.Chtimes(origAbs, t, t)
		}
	} else if clientModAt != nil {
		if t, err := db.ParseTimeUTC(*clientModAt); err == nil {
			_ = os.Chtimes(origAbs, t, t)
		}
	}

	nowStr := db.NowUTC()
	var committedItem MediaItem
	duplicateHit := false

	err = s.db.WithTx(r.Context(), func(tx *sql.Tx) error {
		// Re-check deduplication atomically inside transaction.
		var dupID string
		qErr := tx.QueryRowContext(r.Context(),
			"SELECT id FROM media_items WHERE user_id = ? AND sha256 = ?", p.UserID, actualSHA,
		).Scan(&dupID)
		if qErr == nil {
			duplicateHit = true
			_, _ = tx.ExecContext(r.Context(), "DELETE FROM upload_sessions WHERE id = ? AND user_id = ?", uploadID, p.UserID)
			return nil
		} else if !errors.Is(qErr, sql.ErrNoRows) {
			return qErr
		}

		var takenArg, modArg any
		if takenAt != nil {
			takenArg = *takenAt
		}
		if clientModAt != nil {
			modArg = *clientModAt
		}

		if _, err := tx.ExecContext(r.Context(), `
INSERT INTO media_items (
	id, user_id, original_filename, mime_type, size_bytes, sha256,
	mount_id, storage_path, taken_at, created_at, client_modified_at, source_metadata_json
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			mediaID, p.UserID, origName, mimeType, actualSize, actualSHA,
			mountID, origRel, takenArg, nowStr, modArg, metaJSON,
		); err != nil {
			return err
		}

		// Auto-group into a synced album based on Android BUCKET_DISPLAY_NAME / RELATIVE_PATH.
		if albumName := deriveAlbumName(meta); albumName != "" {
			albumID, err := ensureSyncedAlbumTx(r.Context(), tx, p.UserID, albumName, nowStr)
			if err == nil && albumID != "" {
				_, _ = tx.ExecContext(r.Context(),
					"INSERT OR IGNORE INTO album_items (album_id, media_id, created_at) VALUES (?, ?, ?)",
					albumID, mediaID, nowStr,
				)
			}
		}

		_, err = tx.ExecContext(r.Context(), "DELETE FROM upload_sessions WHERE id = ? AND user_id = ?", uploadID, p.UserID)
		return err
	})
	if err != nil {
		_ = storage.RemoveIfExists(origAbs)
		writeError(w, http.StatusInternalServerError, "db_error", "failed to record uploaded media")
		return
	}

	if duplicateHit {
		_ = storage.RemoveIfExists(origAbs)
		if existing, found, err := s.getMediaBySHA256(r.Context(), p.UserID, actualSHA); err == nil && found {
			writeJSON(w, http.StatusOK, existing)
			return
		}
	}

	// Queue separate preview thumbnail generation asynchronously (never alters original).
	s.thumbs.Enqueue(thumbs.Job{
		MediaID:     mediaID,
		UserID:      p.UserID,
		OrigRelPath: origRel,
		MimeType:    mimeType,
		Store:       targetStore,
	})

	committedItem, _, _ = s.getMediaByID(r.Context(), p.UserID, mediaID)
	writeJSON(w, http.StatusCreated, committedItem)
}

func (s *Server) handleAbortUpload(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	uploadID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}

	mu := s.getUploadLock(uploadID)
	mu.Lock()
	defer func() {
		mu.Unlock()
		s.releaseUploadLock(uploadID)
	}()

	var tempRel, mountID string
	err := s.db.SQL.QueryRowContext(r.Context(),
		"SELECT temp_path, mount_id FROM upload_sessions WHERE id = ? AND user_id = ?", uploadID, p.UserID,
	).Scan(&tempRel, &mountID)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "upload session not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to abort upload")
		return
	}

	targetStore, storeErr := s.mountStoreByID(r.Context(), mountID)
	if storeErr == nil {
		if tempAbs, err := targetStore.ResolveStoredFile(targetStore.TmpDir, tempRel); err == nil {
			_ = storage.RemoveIfExists(tempAbs)
		}
	}
	_, _ = s.db.SQL.ExecContext(r.Context(), "DELETE FROM upload_sessions WHERE id = ? AND user_id = ?", uploadID, p.UserID)
	w.WriteHeader(http.StatusNoContent)
}

func extractTimestamps(meta uploadMetadata) (takenAt *string, clientModAt *string) {
	if meta.DateTakenMs != nil && *meta.DateTakenMs > 0 {
		t := db.FormatTimeUTC(time.UnixMilli(*meta.DateTakenMs))
		takenAt = &t
	}
	if meta.DateModifiedSec != nil && *meta.DateModifiedSec > 0 {
		t := db.FormatTimeUTC(time.Unix(*meta.DateModifiedSec, 0))
		clientModAt = &t
	} else if meta.DateAddedSec != nil && *meta.DateAddedSec > 0 {
		t := db.FormatTimeUTC(time.Unix(*meta.DateAddedSec, 0))
		clientModAt = &t
	}
	return takenAt, clientModAt
}

func deriveAlbumName(meta uploadMetadata) string {
	raw := strings.TrimSpace(meta.BucketDisplayName)
	if raw == "" && meta.RelativePath != "" {
		clean := strings.Trim(filepath.ToSlash(meta.RelativePath), "/")
		if clean != "" {
			parts := strings.Split(clean, "/")
			raw = parts[len(parts)-1]
		}
	}
	raw = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, raw))
	if len(raw) > 80 {
		raw = raw[:80]
	}
	return raw
}

func ensureSyncedAlbumTx(ctx context.Context, tx *sql.Tx, userID, albumName, nowStr string) (string, error) {
	sourceKey := strings.ToLower(strings.TrimSpace(albumName))
	var suppressed int
	if err := tx.QueryRowContext(ctx,
		"SELECT COUNT(1) FROM album_sync_suppressions WHERE user_id = ? AND source_key = ?",
		userID, sourceKey,
	).Scan(&suppressed); err != nil {
		return "", err
	}
	if suppressed > 0 {
		return "", nil
	}

	var id string
	err := tx.QueryRowContext(ctx,
		"SELECT id FROM albums WHERE user_id = ? AND kind = 'synced' AND source_key = ?",
		userID, sourceKey,
	).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	id = scrypto.NewUUID()
	if _, err := tx.ExecContext(ctx, `
INSERT INTO albums (id, user_id, name, kind, source_key, created_at, updated_at)
VALUES (?, ?, ?, 'synced', ?, ?, ?)`,
		id, userID, albumName, sourceKey, nowStr, nowStr,
	); err != nil {
		return "", err
	}
	return id, nil
}
