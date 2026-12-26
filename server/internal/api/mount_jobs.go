package api

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"

	"github.com/reelay/server/internal/audit"
	"github.com/reelay/server/internal/db"
	"github.com/reelay/server/internal/scrypto"
	"github.com/reelay/server/internal/storage"
)

const (
	mountJobKindTransfer = "transfer"
	mountJobKindRemove   = "remove"

	mountJobStateRunning   = "running"
	mountJobStateCompleted = "completed"
	mountJobStateFailed    = "failed"
)

type MountJob struct {
	ID             string
	MountID        string
	MountLabel     string
	Kind           string
	State          string
	TotalFiles     int64
	CompletedFiles int64
	TotalBytes     int64
	CompletedBytes int64
	Error          string
	StartedAt      string
	FinishedAt     string
	ActorUserID    string
}

type MountJobView struct {
	ID             string `json:"id"`
	MountID        string `json:"mount_id"`
	MountLabel     string `json:"mount_label"`
	Kind           string `json:"kind"`
	State          string `json:"state"`
	TotalFiles     int64  `json:"total_files"`
	CompletedFiles int64  `json:"completed_files"`
	TotalBytes     int64  `json:"total_bytes"`
	CompletedBytes int64  `json:"completed_bytes"`
	Error          string `json:"error,omitempty"`
	StartedAt      string `json:"started_at"`
	FinishedAt     string `json:"finished_at,omitempty"`
}

func (j *MountJob) view() MountJobView {
	return MountJobView{
		ID:             j.ID,
		MountID:        j.MountID,
		MountLabel:     j.MountLabel,
		Kind:           j.Kind,
		State:          j.State,
		TotalFiles:     j.TotalFiles,
		CompletedFiles: j.CompletedFiles,
		TotalBytes:     j.TotalBytes,
		CompletedBytes: j.CompletedBytes,
		Error:          j.Error,
		StartedAt:      j.StartedAt,
		FinishedAt:     j.FinishedAt,
	}
}

type mountOpError struct {
	status  int
	code    string
	message string
}

func (e *mountOpError) Error() string { return e.message }

func mountOpErr(status int, code, message string) error {
	return &mountOpError{status: status, code: code, message: message}
}

// startMountJob serializes mount selection and job startup with upload creation
// and mount changes. Exactly one transfer/remove job runs at a time.
func (s *Server) startMountJob(ctx context.Context, actorUserID, mountID, kind string) (MountJobView, error) {
	if kind != mountJobKindTransfer && kind != mountJobKindRemove {
		return MountJobView{}, mountOpErr(400, "invalid_job_kind", "invalid mount job kind")
	}

	s.storageMu.Lock()
	defer s.storageMu.Unlock()

	if s.activeMountJobID != "" {
		return MountJobView{}, mountOpErr(409, "mount_job_active", "another mount transfer/remove operation is already running")
	}
	row, err := s.storageMountRowByID(ctx, mountID)
	if errors.Is(err, errMountNotFound) {
		return MountJobView{}, mountOpErr(404, "mount_not_found", "storage mount not found")
	}
	if err != nil {
		return MountJobView{}, err
	}

	var uploadSessions int
	if err := s.db.SQL.QueryRowContext(ctx,
		"SELECT COUNT(1) FROM upload_sessions WHERE mount_id = ?", mountID,
	).Scan(&uploadSessions); err != nil {
		return MountJobView{}, err
	}
	if uploadSessions > 0 {
		return MountJobView{}, mountOpErr(409, "mount_has_active_uploads", "finish or abort active uploads on this mount first")
	}

	sourceStore, err := s.openMountStoreByPath(row.Path)
	if err != nil {
		return MountJobView{}, mountOpErr(409, "mount_offline", "storage mount is offline; reconnect it first")
	}

	var mediaCount, mediaBytes int64
	if err := s.db.SQL.QueryRowContext(ctx, `
SELECT COUNT(1), COALESCE(SUM(size_bytes), 0)
FROM media_items WHERE mount_id = ?`, mountID,
	).Scan(&mediaCount, &mediaBytes); err != nil {
		return MountJobView{}, err
	}

	jobID := scrypto.NewUUID()
	job := &MountJob{
		ID:          jobID,
		MountID:     row.ID,
		MountLabel:  row.Label,
		Kind:        kind,
		State:       mountJobStateRunning,
		TotalFiles:  mediaCount,
		TotalBytes:  mediaBytes,
		StartedAt:   db.NowUTC(),
		ActorUserID: actorUserID,
	}
	s.mountBusy[row.ID] = true
	s.activeMountJobID = jobID
	s.mountJobsMu.Lock()
	s.mountJobs[jobID] = job
	startedView := job.view()
	s.mountJobsMu.Unlock()

	go s.runMountJob(jobID, row, sourceStore, kind)
	return startedView, nil
}

func (s *Server) currentMountJobView() *MountJobView {
	s.storageMu.Lock()
	defer s.storageMu.Unlock()
	if s.activeMountJobID == "" {
		return nil
	}
	s.mountJobsMu.Lock()
	defer s.mountJobsMu.Unlock()
	job := s.mountJobs[s.activeMountJobID]
	if job == nil {
		return nil
	}
	view := job.view()
	return &view
}

func (s *Server) mountJobByID(id string) (MountJobView, bool) {
	s.mountJobsMu.Lock()
	defer s.mountJobsMu.Unlock()
	job := s.mountJobs[id]
	if job == nil {
		return MountJobView{}, false
	}
	return job.view(), true
}

func (s *Server) updateMountJob(id string, update func(job *MountJob)) {
	s.mountJobsMu.Lock()
	defer s.mountJobsMu.Unlock()
	if job := s.mountJobs[id]; job != nil {
		update(job)
	}
}

func (s *Server) finishMountJob(id, state, errMsg string, removeMount bool) {
	s.storageMu.Lock()
	s.mountJobsMu.Lock()
	job := s.mountJobs[id]
	if job == nil {
		s.mountJobsMu.Unlock()
		s.storageMu.Unlock()
		return
	}
	mountID := job.MountID
	mountLabel := job.MountLabel
	kind := job.Kind
	actorUserID := job.ActorUserID

	if state == mountJobStateCompleted && removeMount {
		var mediaCount, uploadSessions int
		queryErr := s.db.SQL.QueryRow("SELECT COUNT(1) FROM media_items WHERE mount_id = ?", mountID).Scan(&mediaCount)
		if queryErr == nil {
			queryErr = s.db.SQL.QueryRow("SELECT COUNT(1) FROM upload_sessions WHERE mount_id = ?", mountID).Scan(&uploadSessions)
		}
		if queryErr != nil {
			state = mountJobStateFailed
			errMsg = "failed to verify mount before removal: " + queryErr.Error()
		} else if mediaCount > 0 || uploadSessions > 0 {
			state = mountJobStateFailed
			errMsg = "mount still has media or active uploads; removal cancelled"
		} else {
			if _, err := s.db.SQL.Exec("DELETE FROM storage_mounts WHERE id = ?", mountID); err != nil {
				state = mountJobStateFailed
				errMsg = "failed to remove storage mount: " + err.Error()
			}
		}
	}

	job.State = state
	job.Error = errMsg
	job.FinishedAt = db.NowUTC()
	finishedAt := job.FinishedAt
	delete(s.mountBusy, mountID)
	s.activeMountJobID = ""
	s.mountJobsMu.Unlock()
	s.storageMu.Unlock()

	action := "mount_" + kind + "_" + state
	_ = audit.Log(context.Background(), s.db.SQL, audit.Event{
		ActorUserID: actorUserID,
		Action:      action,
		TargetType:  "storage_mount",
		TargetID:    mountID,
		Details: map[string]any{
			"label":       mountLabel,
			"finished_at": finishedAt,
			"error":       errMsg,
		},
	})
}

func (s *Server) runMountJob(jobID string, source storageMountRow, sourceStore *storage.Store, kind string) {
	ctx := context.Background()

	rows, err := s.db.SQL.QueryContext(ctx, `
SELECT id, user_id, storage_path, thumb_path, sha256, size_bytes
FROM media_items WHERE mount_id = ? ORDER BY id`, source.ID)
	if err != nil {
		s.finishMountJob(jobID, mountJobStateFailed, "could not load media on mount: "+err.Error(), false)
		return
	}

	type mediaRow struct {
		ID          string
		UserID      string
		StoragePath string
		ThumbPath   sql.NullString
		SHA256      string
		SizeBytes   int64
	}
	var media []mediaRow
	for rows.Next() {
		var item mediaRow
		if err := rows.Scan(&item.ID, &item.UserID, &item.StoragePath, &item.ThumbPath, &item.SHA256, &item.SizeBytes); err != nil {
			_ = rows.Close()
			s.finishMountJob(jobID, mountJobStateFailed, "could not read media on mount: "+err.Error(), false)
			return
		}
		media = append(media, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		s.finishMountJob(jobID, mountJobStateFailed, "could not read media on mount: "+err.Error(), false)
		return
	}
	_ = rows.Close()

	var totalBytes int64
	for _, item := range media {
		totalBytes += item.SizeBytes
	}
	s.updateMountJob(jobID, func(job *MountJob) {
		job.TotalFiles = int64(len(media))
		job.TotalBytes = totalBytes
	})

	for _, item := range media {
		srcOrig, err := sourceStore.ResolveStoredFile(sourceStore.Originals, item.StoragePath)
		if err != nil {
			s.finishMountJob(jobID, mountJobStateFailed, "invalid original path for "+item.ID, false)
			return
		}
		srcInfo, err := os.Stat(srcOrig)
		if err != nil {
			s.finishMountJob(jobID, mountJobStateFailed, "original file missing for "+item.ID, false)
			return
		}
		var srcThumb string
		var thumbBytes int64
		if item.ThumbPath.Valid && strings.TrimSpace(item.ThumbPath.String) != "" {
			thumb, resolveErr := sourceStore.ResolveStoredFile(sourceStore.Thumbs, item.ThumbPath.String)
			if resolveErr == nil {
				if info, statErr := os.Stat(thumb); statErr == nil && info.Mode().IsRegular() {
					srcThumb = thumb
					thumbBytes = info.Size()
				}
			}
		}

		needed := srcInfo.Size() + thumbBytes
		target, targetStore, err := s.chooseMountForTransfer(ctx, source.ID, needed)
		if err != nil {
			s.finishMountJob(jobID, mountJobStateFailed, "could not transfer "+item.ID+": "+err.Error(), false)
			return
		}
		dstOrig, err := targetStore.ResolveStoredFile(targetStore.Originals, item.StoragePath)
		if err != nil {
			s.finishMountJob(jobID, mountJobStateFailed, "invalid destination original path for "+item.ID, false)
			return
		}
		if err := storage.CopyFileAtomic(srcOrig, dstOrig); err != nil {
			s.finishMountJob(jobID, mountJobStateFailed, "could not copy "+item.ID+": "+err.Error(), false)
			return
		}
		actualSHA, actualSize, err := storage.ComputeFileSHA256(dstOrig)
		if err != nil || actualSize != srcInfo.Size() || !scrypto.ConstantTimeHexEqual(actualSHA, item.SHA256) {
			_ = storage.RemoveIfExists(dstOrig)
			s.finishMountJob(jobID, mountJobStateFailed, "copy verification failed for "+item.ID, false)
			return
		}

		var dstThumb string
		thumbRelArg := any(nil)
		if srcThumb != "" {
			thumb, resolveErr := targetStore.ResolveStoredFile(targetStore.Thumbs, item.ThumbPath.String)
			if resolveErr != nil {
				_ = storage.RemoveIfExists(dstOrig)
				s.finishMountJob(jobID, mountJobStateFailed, "invalid destination thumbnail path for "+item.ID, false)
				return
			}
			if err := storage.CopyFileAtomic(srcThumb, thumb); err != nil {
				_ = storage.RemoveIfExists(dstOrig)
				_ = storage.RemoveIfExists(thumb)
				s.finishMountJob(jobID, mountJobStateFailed, "could not copy thumbnail for "+item.ID+": "+err.Error(), false)
				return
			}
			dstThumb = thumb
			thumbRelArg = item.ThumbPath.String
		}

		res, err := s.db.SQL.ExecContext(ctx,
			"UPDATE media_items SET mount_id = ?, thumb_path = ? WHERE id = ?",
			target.ID, thumbRelArg, item.ID)
		if err != nil {
			_ = storage.RemoveIfExists(dstOrig)
			_ = storage.RemoveIfExists(dstThumb)
			s.finishMountJob(jobID, mountJobStateFailed, "could not update media mount for "+item.ID+": "+err.Error(), false)
			return
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			_ = storage.RemoveIfExists(dstOrig)
			_ = storage.RemoveIfExists(dstThumb)
			s.finishMountJob(jobID, mountJobStateFailed, "media row disappeared while transferring "+item.ID, false)
			return
		}

		_ = storage.RemoveIfExists(srcOrig)
		if srcThumb != "" {
			_ = storage.RemoveIfExists(srcThumb)
		}
		s.updateMountJob(jobID, func(job *MountJob) {
			job.CompletedFiles++
			job.CompletedBytes += item.SizeBytes
		})
	}

	s.finishMountJob(jobID, mountJobStateCompleted, "", kind == mountJobKindRemove)
}

func (s *Server) chooseMountForTransfer(ctx context.Context, sourceMountID string, needed int64) (storageMountRow, *storage.Store, error) {
	rows, err := s.storageMountRows(ctx)
	if err != nil {
		return storageMountRow{}, nil, err
	}
	reservations, _ := s.uploadReservationsByMount(ctx)
	var best storageMountRow
	var bestStore *storage.Store
	var bestAvailable int64 = -1
	for _, row := range rows {
		if row.ID == sourceMountID || !row.Enabled {
			continue
		}
		store, err := s.openMountStoreByPath(row.Path)
		if err != nil {
			continue
		}
		disk := store.DiskStats()
		available := int64(disk.AvailBytes) - reservations[row.ID]
		if available < needed {
			continue
		}
		if available > bestAvailable {
			best = row
			bestStore = store
			bestAvailable = available
		}
	}
	if bestStore == nil {
		return storageMountRow{}, nil, errors.New("no other enabled online mount has enough free space")
	}
	return best, bestStore, nil
}

func (s *Server) uploadReservationsByMount(ctx context.Context) (map[string]int64, error) {
	rows, err := s.db.SQL.QueryContext(ctx, `
SELECT mount_id, COALESCE(SUM(expected_size - received_offset), 0)
FROM upload_sessions
WHERE expires_at > ? AND mount_id IS NOT NULL
GROUP BY mount_id`, db.NowUTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	reserved := make(map[string]int64)
	for rows.Next() {
		var mountID string
		var value int64
		if err := rows.Scan(&mountID, &value); err != nil {
			return nil, err
		}
		reserved[mountID] = value
	}
	return reserved, rows.Err()
}

func (s *Server) logMountJobStart(actorUserID, mountID, mountLabel, kind, ip, userAgent string) {
	_ = audit.Log(context.Background(), s.db.SQL, audit.Event{
		ActorUserID: actorUserID,
		Action:      "mount_" + kind + "_started",
		TargetType:  "storage_mount",
		TargetID:    mountID,
		Details:     map[string]any{"label": mountLabel},
		IPAddress:   ip,
		UserAgent:   userAgent,
	})
}
