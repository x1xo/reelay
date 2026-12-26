package api

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/reelay/server/internal/audit"
	"github.com/reelay/server/internal/auth"
	"github.com/reelay/server/internal/db"
	"github.com/reelay/server/internal/scrypto"
	"github.com/reelay/server/internal/storage"
	"github.com/reelay/server/internal/thumbs"
)

type MediaItem struct {
	ID               string          `json:"id"`
	OriginalFilename string          `json:"original_filename"`
	MimeType         string          `json:"mime_type"`
	SizeBytes        int64           `json:"size_bytes"`
	SHA256           string          `json:"sha256"`
	HasThumbnail     bool            `json:"has_thumbnail"`
	TakenAt          *string         `json:"taken_at,omitempty"`
	CreatedAt        string          `json:"created_at"`
	ClientModifiedAt *string         `json:"client_modified_at,omitempty"`
	SourceMetadata   json.RawMessage `json:"source_metadata"`
	TrashedAt        *string         `json:"trashed_at,omitempty"`
	SortTime         string          `json:"sort_time"`
}

type Album struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Kind         string  `json:"kind"`
	ItemCount    int64   `json:"item_count"`
	CoverMediaID *string `json:"cover_media_id,omitempty"`
	CreatedAt    string  `json:"created_at"`
	UpdatedAt    string  `json:"updated_at"`
}

type albumDeleteResult struct {
	DeletedCount          int `json:"deleted_count"`
	MediaTrashedCount     int `json:"media_trashed_count"`
	SyncedSuppressedCount int `json:"synced_suppressed_count"`
	SkippedCount          int `json:"skipped_count"`
}

type mediaCursor struct {
	SortTime string `json:"t"`
	ID       string `json:"i"`
}

func encodeCursor(sortTime, id string) string {
	b, _ := json.Marshal(mediaCursor{SortTime: sortTime, ID: id})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(raw string) (mediaCursor, error) {
	var c mediaCursor
	if raw == "" {
		return c, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, err
	}
	if !scrypto.IsValidUUID(c.ID) || c.SortTime == "" {
		return c, errors.New("invalid cursor")
	}
	return c, nil
}

func (s *Server) handleListMedia(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	q := r.URL.Query()

	limit := 50
	if lStr := q.Get("limit"); lStr != "" {
		if n, err := strconv.Atoi(lStr); err == nil && n > 0 {
			if n > 200 {
				n = 200
			}
			limit = n
		}
	}

	trashedOnly := q.Get("trashed") == "true" || q.Get("trashed") == "1"
	albumID := strings.ToLower(strings.TrimSpace(q.Get("album_id")))
	if albumID != "" && !scrypto.IsValidUUID(albumID) {
		writeError(w, http.StatusBadRequest, "invalid_album_id", "invalid album_id")
		return
	}

	mediaType := strings.ToLower(strings.TrimSpace(q.Get("media_type")))
	cursorStr := strings.TrimSpace(q.Get("cursor"))
	var cursor mediaCursor
	hasCursor := false
	if cursorStr != "" {
		c, err := decodeCursor(cursorStr)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_cursor", "invalid pagination cursor")
			return
		}
		cursor = c
		hasCursor = true
	}

	// Parameterized SQL query exclusively — zero string concatenation of user values.
	where := []string{"m.user_id = ?"}
	args := []any{p.UserID}

	if trashedOnly {
		where = append(where, "m.trashed_at IS NOT NULL")
	} else {
		where = append(where, "m.trashed_at IS NULL")
	}

	joinClause := ""
	if albumID != "" {
		joinClause = "JOIN album_items ai ON ai.media_id = m.id JOIN albums a ON a.id = ai.album_id"
		where = append(where, "ai.album_id = ? AND a.user_id = ?")
		args = append(args, albumID, p.UserID)
	}

	switch mediaType {
	case "image":
		where = append(where, "m.mime_type LIKE 'image/%'")
	case "video":
		where = append(where, "m.mime_type LIKE 'video/%'")
	}

	sortExpr := "COALESCE(m.taken_at, m.client_modified_at, m.created_at)"
	if trashedOnly {
		sortExpr = "m.trashed_at"
	}
	if hasCursor {
		where = append(where, fmt.Sprintf("(%s < ? OR (%s = ? AND m.id < ?))", sortExpr, sortExpr))
		args = append(args, cursor.SortTime, cursor.SortTime, cursor.ID)
	}

	args = append(args, limit+1)
	query := fmt.Sprintf(`
SELECT m.id, m.original_filename, m.mime_type, m.size_bytes, m.sha256,
       m.thumb_path, m.taken_at, m.created_at, m.client_modified_at,
       m.source_metadata_json, m.trashed_at, %s AS sort_time
FROM media_items m
%s
WHERE %s
ORDER BY sort_time DESC, m.id DESC
LIMIT ?`, sortExpr, joinClause, strings.Join(where, " AND "))

	rows, err := s.db.SQL.QueryContext(r.Context(), query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to list media")
		return
	}
	defer rows.Close()

	items := make([]MediaItem, 0, limit)
	for rows.Next() {
		item, err := scanMediaRow(rows)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "db_error", "failed to scan media")
			return
		}
		items = append(items, item)
	}

	var nextCursor *string
	if len(items) > limit {
		items = items[:limit]
		last := items[limit-1]
		nc := encodeCursor(last.SortTime, last.ID)
		nextCursor = &nc
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"items":       items,
		"next_cursor": nextCursor,
	})
}

func (s *Server) handleGetMedia(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	mediaID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}
	item, found, err := s.getMediaByID(r.Context(), p.UserID, mediaID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to fetch media")
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "media item not found")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// handleServeOriginal streams the exact untouched original bytes with HTTP Range support
// for smooth video playback, while strictly enforcing ownership and safe headers.
func (s *Server) handleServeOriginal(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	mediaID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}

	var origName, mimeType, sha, storageRel, mountID string
	var takenAt sql.NullString
	err := s.db.SQL.QueryRowContext(r.Context(), `
SELECT original_filename, mime_type, sha256, storage_path, taken_at, mount_id
FROM media_items WHERE id = ? AND user_id = ?`,
		mediaID, p.UserID,
	).Scan(&origName, &mimeType, &sha, &storageRel, &takenAt, &mountID)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "media item not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to lookup media")
		return
	}

	targetStore, err := s.mountStoreByID(r.Context(), mountID)
	if err != nil {
		writeMountAccessError(w, err)
		return
	}
	absPath, err := targetStore.ResolveStoredFile(targetStore.Originals, storageRel)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "storage_error", "invalid storage path")
		return
	}
	f, err := os.Open(absPath)
	if err != nil {
		writeError(w, http.StatusNotFound, "file_missing", "original file missing on disk")
		return
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "storage_error", "failed to stat original file")
		return
	}

	safeName := storage.SanitizeFilename(origName)
	disposition := "inline"
	if r.URL.Query().Get("download") == "1" {
		disposition = "attachment"
	}

	h := w.Header()
	h.Set("Content-Type", safeMediaMIME(mimeType))
	h.Set("Content-Disposition", fmt.Sprintf(`%s; filename="%s"`, disposition, safeName))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, max-age=3600")
	h.Set("ETag", `"`+sha+`"`)
	h.Set("X-Media-SHA256", sha)

	modTime := info.ModTime()
	if takenAt.Valid {
		if t, err := db.ParseTimeUTC(takenAt.String); err == nil {
			modTime = t
		}
	}
	http.ServeContent(w, r, safeName, modTime, f)
}

func (s *Server) handleServeThumbnail(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	mediaID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}

	var mimeType, storageRel, mountID string
	var thumbRel sql.NullString
	err := s.db.SQL.QueryRowContext(r.Context(), `
SELECT mime_type, storage_path, thumb_path, mount_id
FROM media_items WHERE id = ? AND user_id = ?`,
		mediaID, p.UserID,
	).Scan(&mimeType, &storageRel, &thumbRel, &mountID)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "media item not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to lookup thumbnail")
		return
	}

	targetStore, err := s.mountStoreByID(r.Context(), mountID)
	if err != nil {
		writeMountAccessError(w, err)
		return
	}
	var absThumb string
	if thumbRel.Valid && thumbRel.String != "" {
		absThumb, err = targetStore.ResolveStoredFile(targetStore.Thumbs, thumbRel.String)
		if err != nil {
			absThumb = ""
		}
	}
	if absThumb == "" {
		// Lazily attempt separate thumbnail generation without touching the original.
		generated, gErr := s.thumbs.Generate(r.Context(), thumbs.Job{
			MediaID:     mediaID,
			UserID:      p.UserID,
			OrigRelPath: storageRel,
			MimeType:    mimeType,
			Store:       targetStore,
		})
		if gErr != nil {
			writeError(w, http.StatusNotFound, "thumbnail_unavailable", "thumbnail unavailable")
			return
		}
		absThumb = generated
	}

	f, err := os.Open(absThumb)
	if err != nil {
		writeError(w, http.StatusNotFound, "thumbnail_unavailable", "thumbnail missing")
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "storage_error", "failed to stat thumbnail")
		return
	}

	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeContent(w, r, mediaID+".jpg", info.ModTime(), f)
}

func (s *Server) handleCheckHashes(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var req struct {
		Hashes []string `json:"hashes"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid json payload")
		return
	}
	if len(req.Hashes) > 500 {
		writeError(w, http.StatusBadRequest, "too_many_hashes", "maximum 500 hashes per batch")
		return
	}

	found := make(map[string]map[string]any)
	if len(req.Hashes) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"existing": found})
		return
	}

	clean := make([]string, 0, len(req.Hashes))
	for _, h := range req.Hashes {
		h = strings.ToLower(strings.TrimSpace(h))
		if scrypto.IsValidSHA256Hex(h) {
			clean = append(clean, h)
		}
	}
	if len(clean) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"existing": found})
		return
	}

	placeholders := make([]string, len(clean))
	args := make([]any, 0, len(clean)+1)
	args = append(args, p.UserID)
	for i, h := range clean {
		placeholders[i] = "?"
		args = append(args, h)
	}

	query := fmt.Sprintf(
		"SELECT sha256, id, trashed_at FROM media_items WHERE user_id = ? AND sha256 IN (%s)",
		strings.Join(placeholders, ","),
	)
	rows, err := s.db.SQL.QueryContext(r.Context(), query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to check hashes")
		return
	}
	defer rows.Close()

	for rows.Next() {
		var sha, id string
		var trashed sql.NullString
		if err := rows.Scan(&sha, &id, &trashed); err == nil {
			found[sha] = map[string]any{
				"media_id": id,
				"trashed":  trashed.Valid,
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"existing": found})
}

func (s *Server) handleTrashMedia(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	mediaID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}
	nowStr := db.NowUTC()
	res, err := s.db.SQL.ExecContext(r.Context(),
		"UPDATE media_items SET trashed_at = COALESCE(trashed_at, ?) WHERE id = ? AND user_id = ?",
		nowStr, mediaID, p.UserID,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to trash media")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeError(w, http.StatusNotFound, "not_found", "media item not found")
		return
	}
	item, _, _ := s.getMediaByID(r.Context(), p.UserID, mediaID)
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) handleTrashBySHA256(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var req struct {
		Hashes []string `json:"hashes"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid json payload")
		return
	}
	if len(req.Hashes) == 0 || len(req.Hashes) > 100 {
		writeError(w, http.StatusBadRequest, "invalid_request", "provide between 1 and 100 hashes")
		return
	}

	nowStr := db.NowUTC()
	trashed := 0
	for _, h := range req.Hashes {
		h = strings.ToLower(strings.TrimSpace(h))
		if !scrypto.IsValidSHA256Hex(h) {
			continue
		}
		res, err := s.db.SQL.ExecContext(r.Context(),
			"UPDATE media_items SET trashed_at = COALESCE(trashed_at, ?) WHERE user_id = ? AND sha256 = ? AND trashed_at IS NULL",
			nowStr, p.UserID, h,
		)
		if err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				trashed += int(n)
			}
		}
	}
	if trashed > 0 {
		_ = audit.Log(r.Context(), s.db.SQL, audit.Event{
			ActorUserID: p.UserID,
			Action:      "media_trashed_from_device",
			TargetType:  "user",
			TargetID:    p.UserID,
			Details:     map[string]any{"count": trashed},
			IPAddress:   auth.ClientIP(r),
			UserAgent:   r.UserAgent(),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"trashed_count": trashed})
}

const maxBulkIDs = 200

// decodeBulkIDs parses and validates a bounded, deduplicated UUID list for bulk actions.
func decodeBulkIDs(w http.ResponseWriter, r *http.Request) ([]string, bool) {
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid json payload")
		return nil, false
	}
	if len(req.IDs) == 0 || len(req.IDs) > maxBulkIDs {
		writeError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("provide between 1 and %d ids", maxBulkIDs))
		return nil, false
	}

	ids := make([]string, 0, len(req.IDs))
	seen := make(map[string]struct{}, len(req.IDs))
	for _, raw := range req.IDs {
		id := strings.ToLower(strings.TrimSpace(raw))
		if !scrypto.IsValidUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_id", "invalid identifier")
			return nil, false
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids, true
}

func sqlPlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func bulkIDArgs(ids []string) []any {
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	return args
}

func (s *Server) handleBulkTrashMedia(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	ids, ok := decodeBulkIDs(w, r)
	if !ok {
		return
	}

	args := make([]any, 0, len(ids)+2)
	args = append(args, db.NowUTC(), p.UserID)
	args = append(args, bulkIDArgs(ids)...)
	query := fmt.Sprintf(
		"UPDATE media_items SET trashed_at = COALESCE(trashed_at, ?) WHERE user_id = ? AND id IN (%s)",
		sqlPlaceholders(len(ids)),
	)

	var trashed int64
	err := s.db.WithTx(r.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(r.Context(), query, args...)
		if err != nil {
			return err
		}
		trashed, _ = res.RowsAffected()
		if trashed == 0 {
			return nil
		}
		return audit.Log(r.Context(), tx, audit.Event{
			ActorUserID: p.UserID,
			Action:      "media_bulk_trashed",
			TargetType:  "user",
			TargetID:    p.UserID,
			Details:     map[string]any{"count": trashed, "requested": len(ids)},
			IPAddress:   auth.ClientIP(r),
			UserAgent:   r.UserAgent(),
		})
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to trash media")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"trashed_count":   trashed,
		"requested_count": len(ids),
	})
}

func (s *Server) handleBulkRestoreMedia(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	ids, ok := decodeBulkIDs(w, r)
	if !ok {
		return
	}

	args := make([]any, 0, len(ids)+1)
	args = append(args, p.UserID)
	args = append(args, bulkIDArgs(ids)...)
	query := fmt.Sprintf(
		"UPDATE media_items SET trashed_at = NULL WHERE user_id = ? AND trashed_at IS NOT NULL AND id IN (%s)",
		sqlPlaceholders(len(ids)),
	)

	var restored int64
	err := s.db.WithTx(r.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(r.Context(), query, args...)
		if err != nil {
			return err
		}
		restored, _ = res.RowsAffected()
		if restored == 0 {
			return nil
		}
		return audit.Log(r.Context(), tx, audit.Event{
			ActorUserID: p.UserID,
			Action:      "media_bulk_restored",
			TargetType:  "user",
			TargetID:    p.UserID,
			Details:     map[string]any{"count": restored, "requested": len(ids)},
			IPAddress:   auth.ClientIP(r),
			UserAgent:   r.UserAgent(),
		})
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to restore media")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"restored_count":  restored,
		"requested_count": len(ids),
	})
}

func (s *Server) handleBulkDeleteMedia(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	ids, ok := decodeBulkIDs(w, r)
	if !ok {
		return
	}

	type fileRef struct {
		id         string
		storageRel string
		thumbRel   string
		mountID    string
	}
	refs := make([]fileRef, 0, len(ids))
	in := sqlPlaceholders(len(ids))
	args := append([]any{p.UserID}, bulkIDArgs(ids)...)
	selectQuery := fmt.Sprintf(
		"SELECT id, storage_path, thumb_path, mount_id FROM media_items WHERE user_id = ? AND trashed_at IS NOT NULL AND id IN (%s)",
		in,
	)
	deleteQuery := fmt.Sprintf(
		"DELETE FROM media_items WHERE user_id = ? AND trashed_at IS NOT NULL AND id IN (%s)",
		in,
	)

	err := s.db.WithTx(r.Context(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(r.Context(), selectQuery, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var ref fileRef
			var th sql.NullString
			if err := rows.Scan(&ref.id, &ref.storageRel, &th, &ref.mountID); err != nil {
				_ = rows.Close()
				return err
			}
			ref.thumbRel = th.String
			refs = append(refs, ref)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		if len(refs) == 0 {
			return nil
		}
		if _, err := tx.ExecContext(r.Context(), deleteQuery, args...); err != nil {
			return err
		}
		return audit.Log(r.Context(), tx, audit.Event{
			ActorUserID: p.UserID,
			Action:      "media_bulk_permanent_delete",
			TargetType:  "user",
			TargetID:    p.UserID,
			Details:     map[string]any{"count": len(refs), "requested": len(ids)},
			IPAddress:   auth.ClientIP(r),
			UserAgent:   r.UserAgent(),
		})
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to delete media")
		return
	}

	stores := make(map[string]*storage.Store)
	for _, ref := range refs {
		store := stores[ref.mountID]
		if store == nil {
			store, _ = s.mountStoreByID(r.Context(), ref.mountID)
			stores[ref.mountID] = store
		}
		if store == nil {
			continue
		}
		if abs, err := store.ResolveStoredFile(store.Originals, ref.storageRel); err == nil {
			_ = storage.RemoveIfExists(abs)
		}
		if ref.thumbRel != "" {
			if abs, err := store.ResolveStoredFile(store.Thumbs, ref.thumbRel); err == nil {
				_ = storage.RemoveIfExists(abs)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted_count":   len(refs),
		"skipped_count":   len(ids) - len(refs),
		"requested_count": len(ids),
	})
}

func (s *Server) handleRestoreMedia(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	mediaID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}
	res, err := s.db.SQL.ExecContext(r.Context(),
		"UPDATE media_items SET trashed_at = NULL WHERE id = ? AND user_id = ?",
		mediaID, p.UserID,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to restore media")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeError(w, http.StatusNotFound, "not_found", "media item not found")
		return
	}
	item, _, _ := s.getMediaByID(r.Context(), p.UserID, mediaID)
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) handleDeleteMedia(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	mediaID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}
	force := r.URL.Query().Get("force") == "true"

	var storageRel, mountID string
	var thumbRel, trashedAt sql.NullString
	err := s.db.SQL.QueryRowContext(r.Context(),
		"SELECT storage_path, thumb_path, trashed_at, mount_id FROM media_items WHERE id = ? AND user_id = ?",
		mediaID, p.UserID,
	).Scan(&storageRel, &thumbRel, &trashedAt, &mountID)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "media item not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to lookup media")
		return
	}
	if !trashedAt.Valid && !force {
		writeError(w, http.StatusConflict, "not_trashed", "move item to trash before permanent deletion (or pass ?force=true)")
		return
	}

	err = s.db.WithTx(r.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(r.Context(),
			"DELETE FROM media_items WHERE id = ? AND user_id = ?", mediaID, p.UserID,
		); err != nil {
			return err
		}
		return audit.Log(r.Context(), tx, audit.Event{
			ActorUserID: p.UserID,
			Action:      "media_permanent_delete",
			TargetType:  "media",
			TargetID:    mediaID,
			IPAddress:   auth.ClientIP(r),
			UserAgent:   r.UserAgent(),
		})
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to delete media record")
		return
	}

	if store, err := s.mountStoreByID(r.Context(), mountID); err == nil {
		if abs, err := store.ResolveStoredFile(store.Originals, storageRel); err == nil {
			_ = storage.RemoveIfExists(abs)
		}
		if thumbRel.Valid && thumbRel.String != "" {
			if abs, err := store.ResolveStoredFile(store.Thumbs, thumbRel.String); err == nil {
				_ = storage.RemoveIfExists(abs)
			}
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleEmptyTrash(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())

	type fileRef struct {
		id         string
		storageRel string
		thumbRel   string
		mountID    string
	}
	var refs []fileRef
	err := s.db.WithTx(r.Context(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(r.Context(),
			"SELECT id, storage_path, thumb_path, mount_id FROM media_items WHERE user_id = ? AND trashed_at IS NOT NULL",
			p.UserID,
		)
		if err != nil {
			return err
		}
		for rows.Next() {
			var ref fileRef
			var th sql.NullString
			if err := rows.Scan(&ref.id, &ref.storageRel, &th, &ref.mountID); err == nil {
				ref.thumbRel = th.String
				refs = append(refs, ref)
			}
		}
		_ = rows.Close()

		if len(refs) == 0 {
			return nil
		}
		if _, err := tx.ExecContext(r.Context(),
			"DELETE FROM media_items WHERE user_id = ? AND trashed_at IS NOT NULL", p.UserID,
		); err != nil {
			return err
		}
		return audit.Log(r.Context(), tx, audit.Event{
			ActorUserID: p.UserID,
			Action:      "trash_emptied",
			TargetType:  "user",
			TargetID:    p.UserID,
			Details:     map[string]any{"deleted_count": len(refs)},
			IPAddress:   auth.ClientIP(r),
			UserAgent:   r.UserAgent(),
		})
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to empty trash")
		return
	}

	stores := make(map[string]*storage.Store)
	for _, ref := range refs {
		store := stores[ref.mountID]
		if store == nil {
			store, _ = s.mountStoreByID(r.Context(), ref.mountID)
			stores[ref.mountID] = store
		}
		if store == nil {
			continue
		}
		if abs, err := store.ResolveStoredFile(store.Originals, ref.storageRel); err == nil {
			_ = storage.RemoveIfExists(abs)
		}
		if ref.thumbRel != "" {
			if abs, err := store.ResolveStoredFile(store.Thumbs, ref.thumbRel); err == nil {
				_ = storage.RemoveIfExists(abs)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted_count": len(refs)})
}

func (s *Server) handleListAlbums(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	rows, err := s.db.SQL.QueryContext(r.Context(), `
SELECT a.id, a.name, a.kind, a.created_at, a.updated_at,
       COUNT(m.id) AS item_count,
       (SELECT m2.id
        FROM album_items ai2
        JOIN media_items m2 ON m2.id = ai2.media_id
        WHERE ai2.album_id = a.id AND m2.trashed_at IS NULL
        ORDER BY COALESCE(m2.taken_at, m2.client_modified_at, m2.created_at) DESC, m2.id DESC
        LIMIT 1) AS cover_id
FROM albums a
LEFT JOIN album_items ai ON ai.album_id = a.id
LEFT JOIN media_items m ON m.id = ai.media_id AND m.trashed_at IS NULL
WHERE a.user_id = ?
GROUP BY a.id
ORDER BY a.kind ASC, a.name COLLATE NOCASE ASC`, p.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to list albums")
		return
	}
	defer rows.Close()

	albums := make([]Album, 0)
	for rows.Next() {
		var a Album
		var cover sql.NullString
		if err := rows.Scan(&a.ID, &a.Name, &a.Kind, &a.CreatedAt, &a.UpdatedAt, &a.ItemCount, &cover); err != nil {
			writeError(w, http.StatusInternalServerError, "db_error", "failed to scan album")
			return
		}
		if cover.Valid {
			c := cover.String
			a.CoverMediaID = &c
		}
		albums = append(albums, a)
	}
	writeJSON(w, http.StatusOK, map[string]any{"albums": albums})
}

func (s *Server) handleCreateAlbum(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid json payload")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 80 {
		writeError(w, http.StatusBadRequest, "invalid_name", "album name must be 1 to 80 characters")
		return
	}

	id := scrypto.NewUUID()
	nowStr := db.NowUTC()
	_, err := s.db.SQL.ExecContext(r.Context(), `
INSERT INTO albums (id, user_id, name, kind, created_at, updated_at)
VALUES (?, ?, ?, 'custom', ?, ?)`, id, p.UserID, name, nowStr, nowStr)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to create album")
		return
	}
	writeJSON(w, http.StatusCreated, Album{
		ID:        id,
		Name:      name,
		Kind:      "custom",
		ItemCount: 0,
		CreatedAt: nowStr,
		UpdatedAt: nowStr,
	})
}

func (s *Server) handleUpdateAlbum(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	albumID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid json payload")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 80 {
		writeError(w, http.StatusBadRequest, "invalid_name", "album name must be 1 to 80 characters")
		return
	}
	nowStr := db.NowUTC()
	res, err := s.db.SQL.ExecContext(r.Context(),
		"UPDATE albums SET name = ?, updated_at = ? WHERE id = ? AND user_id = ?",
		name, nowStr, albumID, p.UserID,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to rename album")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeError(w, http.StatusNotFound, "not_found", "album not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": albumID, "name": name, "updated_at": nowStr})
}

// deleteAlbums permanently removes the selected albums, moves every non-trashed media item in
// them to Trash, and suppresses automatic recreation for deleted synced-folder albums.
func (s *Server) deleteAlbums(r *http.Request, userID string, ids []string) (albumDeleteResult, error) {
	ctx := r.Context()
	result := albumDeleteResult{SkippedCount: len(ids)}
	if len(ids) == 0 {
		return result, nil
	}

	type albumRef struct {
		id        string
		kind      string
		sourceKey string
	}

	in := sqlPlaceholders(len(ids))
	albumArgs := append([]any{userID}, bulkIDArgs(ids)...)
	nowStr := db.NowUTC()
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, fmt.Sprintf(`
SELECT id, kind, COALESCE(source_key, '')
FROM albums
WHERE user_id = ? AND id IN (%s)`, in), albumArgs...)
		if err != nil {
			return err
		}
		var refs []albumRef
		for rows.Next() {
			var ref albumRef
			if err := rows.Scan(&ref.id, &ref.kind, &ref.sourceKey); err != nil {
				_ = rows.Close()
				return err
			}
			refs = append(refs, ref)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		if len(refs) == 0 {
			result.SkippedCount = len(ids)
			return nil
		}

		foundIDs := make([]string, 0, len(refs))
		for _, ref := range refs {
			foundIDs = append(foundIDs, ref.id)
		}
		foundIn := sqlPlaceholders(len(foundIDs))

		mediaArgs := make([]any, 0, len(foundIDs)+2)
		mediaArgs = append(mediaArgs, nowStr, userID)
		mediaArgs = append(mediaArgs, bulkIDArgs(foundIDs)...)
		mediaRes, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE media_items SET trashed_at = ?
WHERE user_id = ? AND trashed_at IS NULL
  AND id IN (
      SELECT ai.media_id FROM album_items ai WHERE ai.album_id IN (%s)
  )`, foundIn), mediaArgs...)
		if err != nil {
			return err
		}
		mediaTrashed, _ := mediaRes.RowsAffected()

		deleteArgs := append([]any{userID}, bulkIDArgs(foundIDs)...)
		albumRes, err := tx.ExecContext(ctx, fmt.Sprintf(
			"DELETE FROM albums WHERE user_id = ? AND id IN (%s)", foundIn,
		), deleteArgs...)
		if err != nil {
			return err
		}
		deleted, _ := albumRes.RowsAffected()

		suppressed := 0
		for _, ref := range refs {
			if ref.kind != "synced" || ref.sourceKey == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, `
INSERT INTO album_sync_suppressions (user_id, source_key, created_at)
VALUES (?, ?, ?)
ON CONFLICT(user_id, source_key) DO UPDATE SET created_at = excluded.created_at`,
				userID, ref.sourceKey, nowStr,
			); err != nil {
				return err
			}
			suppressed++
		}

		result.DeletedCount = int(deleted)
		result.MediaTrashedCount = int(mediaTrashed)
		result.SyncedSuppressedCount = suppressed
		result.SkippedCount = len(ids) - len(refs)

		return audit.Log(ctx, tx, audit.Event{
			ActorUserID: userID,
			Action:      "album_deleted",
			TargetType:  "user",
			TargetID:    userID,
			Details: map[string]any{
				"deleted_count":           result.DeletedCount,
				"media_trashed_count":     result.MediaTrashedCount,
				"synced_suppressed_count": result.SyncedSuppressedCount,
				"skipped_count":           result.SkippedCount,
			},
			IPAddress: auth.ClientIP(r),
			UserAgent: r.UserAgent(),
		})
	})
	return result, err
}

func (s *Server) handleDeleteAlbum(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	albumID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}
	result, err := s.deleteAlbums(r, p.UserID, []string{albumID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to delete album")
		return
	}
	if result.DeletedCount == 0 {
		writeError(w, http.StatusNotFound, "not_found", "album not found")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleBulkDeleteAlbums(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	ids, ok := decodeBulkIDs(w, r)
	if !ok {
		return
	}
	result, err := s.deleteAlbums(r, p.UserID, ids)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to delete albums")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleAddAlbumItems(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	albumID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		MediaIDs []string `json:"media_ids"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid json payload")
		return
	}
	if len(req.MediaIDs) == 0 || len(req.MediaIDs) > 200 {
		writeError(w, http.StatusBadRequest, "invalid_request", "provide between 1 and 200 media_ids")
		return
	}

	nowStr := db.NowUTC()
	added := 0
	err := s.db.WithTx(r.Context(), func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(r.Context(),
			"SELECT COUNT(1) FROM albums WHERE id = ? AND user_id = ?", albumID, p.UserID,
		).Scan(&exists); err != nil || exists == 0 {
			return sql.ErrNoRows
		}
		for _, mid := range req.MediaIDs {
			mid = strings.ToLower(strings.TrimSpace(mid))
			if !scrypto.IsValidUUID(mid) {
				continue
			}
			// Verify ownership of EVERY media item before linking (strict IDOR prevention).
			var owned int
			if err := tx.QueryRowContext(r.Context(),
				"SELECT COUNT(1) FROM media_items WHERE id = ? AND user_id = ?", mid, p.UserID,
			).Scan(&owned); err != nil || owned == 0 {
				continue
			}
			res, err := tx.ExecContext(r.Context(),
				"INSERT OR IGNORE INTO album_items (album_id, media_id, created_at) VALUES (?, ?, ?)",
				albumID, mid, nowStr,
			)
			if err == nil {
				if n, _ := res.RowsAffected(); n > 0 {
					added++
				}
			}
		}
		_, _ = tx.ExecContext(r.Context(), "UPDATE albums SET updated_at = ? WHERE id = ?", nowStr, albumID)
		return nil
	})
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "album not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to update album")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"added": added})
}

func (s *Server) handleRemoveAlbumItem(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	albumID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}
	mediaID, ok := mustUUIDParam(w, r, "media_id")
	if !ok {
		return
	}

	var exists int
	if err := s.db.SQL.QueryRowContext(r.Context(),
		"SELECT COUNT(1) FROM albums WHERE id = ? AND user_id = ?", albumID, p.UserID,
	).Scan(&exists); err != nil || exists == 0 {
		writeError(w, http.StatusNotFound, "not_found", "album not found")
		return
	}

	_, err := s.db.SQL.ExecContext(r.Context(),
		"DELETE FROM album_items WHERE album_id = ? AND media_id = ?", albumID, mediaID,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to remove item from album")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getMediaByID(ctx context.Context, userID, mediaID string) (MediaItem, bool, error) {
	row := s.db.SQL.QueryRowContext(ctx, `
SELECT m.id, m.original_filename, m.mime_type, m.size_bytes, m.sha256,
       m.thumb_path, m.taken_at, m.created_at, m.client_modified_at,
       m.source_metadata_json, m.trashed_at,
       COALESCE(m.taken_at, m.client_modified_at, m.created_at) AS sort_time
FROM media_items m
WHERE m.id = ? AND m.user_id = ?`, mediaID, userID)
	item, err := scanMediaRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return MediaItem{}, false, nil
	}
	if err != nil {
		return MediaItem{}, false, err
	}
	return item, true, nil
}

func (s *Server) getMediaBySHA256(ctx context.Context, userID, sha string) (MediaItem, bool, error) {
	row := s.db.SQL.QueryRowContext(ctx, `
SELECT m.id, m.original_filename, m.mime_type, m.size_bytes, m.sha256,
       m.thumb_path, m.taken_at, m.created_at, m.client_modified_at,
       m.source_metadata_json, m.trashed_at,
       COALESCE(m.taken_at, m.client_modified_at, m.created_at) AS sort_time
FROM media_items m
WHERE m.user_id = ? AND m.sha256 = ?`, userID, sha)
	item, err := scanMediaRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return MediaItem{}, false, nil
	}
	if err != nil {
		return MediaItem{}, false, err
	}
	return item, true, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanMediaRow(r rowScanner) (MediaItem, error) {
	var m MediaItem
	var thumb, taken, clientMod, trashed sql.NullString
	var metaStr string
	err := r.Scan(
		&m.ID, &m.OriginalFilename, &m.MimeType, &m.SizeBytes, &m.SHA256,
		&thumb, &taken, &m.CreatedAt, &clientMod, &metaStr, &trashed, &m.SortTime,
	)
	if err != nil {
		return m, err
	}
	m.HasThumbnail = thumb.Valid && thumb.String != ""
	if taken.Valid {
		t := taken.String
		m.TakenAt = &t
	}
	if clientMod.Valid {
		t := clientMod.String
		m.ClientModifiedAt = &t
	}
	if trashed.Valid {
		t := trashed.String
		m.TrashedAt = &t
	}
	if json.Valid([]byte(metaStr)) {
		m.SourceMetadata = json.RawMessage(metaStr)
	} else {
		m.SourceMetadata = json.RawMessage("{}")
	}
	return m, nil
}

func safeMediaMIME(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if strings.HasPrefix(raw, "image/") || strings.HasPrefix(raw, "video/") {
		// Prevent HTML/SVG script execution if a client somehow tagged image/svg+xml.
		if strings.Contains(raw, "svg") || strings.Contains(raw, "html") {
			return "application/octet-stream"
		}
		return raw
	}
	return "application/octet-stream"
}

var _ = time.Now
