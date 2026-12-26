package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/reelay/server/internal/storage"
)

var errMountNotFound = errors.New("storage mount not found")
var errNoStorageMount = errors.New("no enabled online storage mount is available")
var errNoStorageSpace = errors.New("no storage mount has enough free space")

type storageMountRow struct {
	ID        string
	Label     string
	Path      string
	Enabled   bool
	CreatedAt string
	UpdatedAt string
}

type StorageMountView struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Path       string `json:"path"`
	Enabled    bool   `json:"enabled"`
	Online     bool   `json:"online"`
	Busy       bool   `json:"busy"`
	TotalBytes uint64 `json:"total_bytes"`
	FreeBytes  uint64 `json:"free_bytes"`
	AvailBytes uint64 `json:"avail_bytes"`
	UsedBytes  int64  `json:"used_bytes"`
	MediaCount int64  `json:"media_count"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

type mountMediaStats struct {
	MediaCount int64
	UsedBytes  int64
}

func (s *Server) storageMountRows(ctx context.Context) ([]storageMountRow, error) {
	rows, err := s.db.SQL.QueryContext(ctx, `
SELECT id, label, path, enabled, created_at, updated_at
FROM storage_mounts
ORDER BY label COLLATE NOCASE ASC, created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	mounts := make([]storageMountRow, 0)
	for rows.Next() {
		var row storageMountRow
		if err := rows.Scan(&row.ID, &row.Label, &row.Path, &row.Enabled, &row.CreatedAt, &row.UpdatedAt); err != nil {
			return nil, err
		}
		mounts = append(mounts, row)
	}
	return mounts, rows.Err()
}

func (s *Server) storageMountRowByID(ctx context.Context, mountID string) (storageMountRow, error) {
	var row storageMountRow
	err := s.db.SQL.QueryRowContext(ctx, `
SELECT id, label, path, enabled, created_at, updated_at
FROM storage_mounts WHERE id = ?`, mountID,
	).Scan(&row.ID, &row.Label, &row.Path, &row.Enabled, &row.CreatedAt, &row.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return storageMountRow{}, errMountNotFound
	}
	return row, err
}

func (s *Server) mountMediaStats(ctx context.Context) (map[string]mountMediaStats, error) {
	rows, err := s.db.SQL.QueryContext(ctx, `
SELECT mount_id, COUNT(1), COALESCE(SUM(size_bytes), 0)
FROM media_items
WHERE mount_id IS NOT NULL
GROUP BY mount_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stats := make(map[string]mountMediaStats)
	for rows.Next() {
		var mountID string
		var stat mountMediaStats
		if err := rows.Scan(&mountID, &stat.MediaCount, &stat.UsedBytes); err != nil {
			return nil, err
		}
		stats[mountID] = stat
	}
	return stats, rows.Err()
}

func (s *Server) openMountStoreByPath(path string) (*storage.Store, error) {
	return storage.OpenMountStore(path, s.cfg.AllowNonMountStorage)
}

func (s *Server) mountStoreByID(ctx context.Context, mountID string) (*storage.Store, error) {
	if strings.TrimSpace(mountID) == "" {
		return nil, errMountNotFound
	}
	var path string
	err := s.db.SQL.QueryRowContext(ctx, "SELECT path FROM storage_mounts WHERE id = ?", mountID).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errMountNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.openMountStoreByPath(path)
}

// chooseUploadMountLocked must be called with s.storageMu held. It chooses the
// enabled, online mount with the greatest free space that can hold the upload,
// after accounting for in-flight upload reservations.
func (s *Server) chooseUploadMountLocked(ctx context.Context, expectedSize int64) (storageMountRow, *storage.Store, error) {
	rows, err := s.storageMountRows(ctx)
	if err != nil {
		return storageMountRow{}, nil, err
	}
	reservations, err := s.uploadReservationsByMount(ctx)
	if err != nil {
		return storageMountRow{}, nil, err
	}
	var bestRow storageMountRow
	var bestStore *storage.Store
	var bestAvailable int64 = -1
	usableMounts := 0
	for _, row := range rows {
		if !row.Enabled || s.mountBusy[row.ID] {
			continue
		}
		store, err := s.openMountStoreByPath(row.Path)
		if err != nil {
			continue
		}
		usableMounts++
		disk := store.DiskStats()
		available := int64(disk.AvailBytes) - reservations[row.ID]
		if available < expectedSize {
			continue
		}
		if available > bestAvailable {
			bestRow = row
			bestStore = store
			bestAvailable = available
		}
	}
	if bestStore != nil {
		return bestRow, bestStore, nil
	}
	if usableMounts == 0 {
		return storageMountRow{}, nil, errNoStorageMount
	}
	return storageMountRow{}, nil, errNoStorageSpace
}

func (s *Server) storageMountViews(ctx context.Context) ([]StorageMountView, error) {
	s.storageMu.Lock()
	busy := make(map[string]bool, len(s.mountBusy))
	for id, value := range s.mountBusy {
		busy[id] = value
	}
	s.storageMu.Unlock()
	return s.storageMountViewsLocked(ctx, busy)
}

// storageMountViewsLocked must be called with s.storageMu held.
func (s *Server) storageMountViewsLocked(ctx context.Context, busy map[string]bool) ([]StorageMountView, error) {
	rows, err := s.storageMountRows(ctx)
	if err != nil {
		return nil, err
	}
	stats, err := s.mountMediaStats(ctx)
	if err != nil {
		return nil, err
	}

	views := make([]StorageMountView, 0, len(rows))
	for _, row := range rows {
		view := StorageMountView{
			ID:         row.ID,
			Label:      row.Label,
			Path:       row.Path,
			Enabled:    row.Enabled,
			Busy:       busy[row.ID],
			CreatedAt:  row.CreatedAt,
			UpdatedAt:  row.UpdatedAt,
			MediaCount: stats[row.ID].MediaCount,
			UsedBytes:  stats[row.ID].UsedBytes,
		}
		if store, err := s.openMountStoreByPath(row.Path); err == nil {
			view.Online = true
			disk := store.DiskStats()
			view.TotalBytes = disk.TotalBytes
			view.FreeBytes = disk.FreeBytes
			view.AvailBytes = disk.AvailBytes
		}
		views = append(views, view)
	}
	return views, nil
}

func aggregateMountDisk(views []StorageMountView) storage.DiskStats {
	var total storage.DiskStats
	for _, view := range views {
		if !view.Online {
			continue
		}
		total.TotalBytes += view.TotalBytes
		total.FreeBytes += view.FreeBytes
		total.AvailBytes += view.AvailBytes
	}
	return total
}

func writeMountAccessError(w http.ResponseWriter, err error) {
	if errors.Is(err, storage.ErrMountOffline) {
		writeError(w, http.StatusServiceUnavailable, "mount_offline", "the storage mount is offline; retry when it reconnects")
		return
	}
	if errors.Is(err, errMountNotFound) {
		writeError(w, http.StatusInternalServerError, "storage_error", "media storage mount is missing")
		return
	}
	writeError(w, http.StatusInternalServerError, "storage_error", "storage is unavailable")
}
