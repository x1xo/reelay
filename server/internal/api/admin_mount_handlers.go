package api

import (
	"database/sql"
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/reelay/server/internal/audit"
	"github.com/reelay/server/internal/auth"
	"github.com/reelay/server/internal/db"
	"github.com/reelay/server/internal/scrypto"
	"github.com/reelay/server/internal/storage"
)

func (s *Server) handleAdminListMounts(w http.ResponseWriter, r *http.Request) {
	views, err := s.storageMountViews(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to list storage mounts")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"mounts":     views,
		"active_job": s.currentMountJobView(),
	})
}

func (s *Server) handleAdminAddMount(w http.ResponseWriter, r *http.Request) {
	actor, _ := auth.PrincipalFromContext(r.Context())
	var req struct {
		Label string `json:"label"`
		Path  string `json:"path"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid json payload")
		return
	}
	label := strings.TrimSpace(req.Label)
	path := strings.TrimSpace(req.Path)
	if label == "" {
		writeError(w, http.StatusBadRequest, "invalid_label", "mount label is required")
		return
	}
	if len(label) > 80 {
		writeError(w, http.StatusBadRequest, "invalid_label", "mount label must be at most 80 characters")
		return
	}
	if path == "" {
		writeError(w, http.StatusBadRequest, "invalid_path", "mount path is required")
		return
	}

	s.storageMu.Lock()
	defer s.storageMu.Unlock()

	canonical, err := storage.ResolveMountPoint(path, s.cfg.AllowNonMountStorage)
	if err != nil {
		writeError(w, http.StatusBadRequest, "mount_path_invalid", err.Error())
		return
	}

	existing, err := s.storageMountRows(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to check storage mounts")
		return
	}
	for _, row := range existing {
		if row.Path == canonical {
			writeError(w, http.StatusConflict, "mount_path_exists", "that mount point is already registered")
			return
		}
		if strings.HasPrefix(canonical, row.Path+string(filepath.Separator)) ||
			strings.HasPrefix(row.Path, canonical+string(filepath.Separator)) {
			writeError(w, http.StatusConflict, "mount_path_nested", "storage mount points cannot be nested inside one another")
			return
		}
	}

	if _, err := storage.New(storage.MountDataRoot(canonical)); err != nil {
		writeError(w, http.StatusInternalServerError, "storage_error", "failed to initialize the Reelay storage folder on that mount: "+err.Error())
		return
	}

	mountID := scrypto.NewUUID()
	now := db.NowUTC()
	if _, err := s.db.SQL.ExecContext(r.Context(), `
INSERT INTO storage_mounts (id, label, path, enabled, created_at, updated_at)
VALUES (?, ?, ?, 1, ?, ?)`, mountID, label, canonical, now, now); err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to save storage mount")
		return
	}
	_ = audit.Log(r.Context(), s.db.SQL, audit.Event{
		ActorUserID: actor.UserID,
		Action:      "mount_added",
		TargetType:  "storage_mount",
		TargetID:    mountID,
		Details:     map[string]any{"label": label, "path": canonical},
		IPAddress:   auth.ClientIP(r),
		UserAgent:   r.UserAgent(),
	})

	views, err := s.storageMountViewsLocked(r.Context(), s.mountBusy)
	if err != nil {
		writeJSON(w, http.StatusCreated, map[string]any{"id": mountID, "label": label, "path": canonical, "enabled": true})
		return
	}
	for _, view := range views {
		if view.ID == mountID {
			writeJSON(w, http.StatusCreated, view)
			return
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": mountID, "label": label, "path": canonical, "enabled": true})
}

func (s *Server) handleAdminUpdateMount(w http.ResponseWriter, r *http.Request) {
	actor, _ := auth.PrincipalFromContext(r.Context())
	mountID := r.PathValue("id")
	var req struct {
		Label   *string `json:"label"`
		Enabled *bool   `json:"enabled"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid json payload")
		return
	}
	if req.Label == nil && req.Enabled == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "provide label and/or enabled")
		return
	}

	s.storageMu.Lock()
	defer s.storageMu.Unlock()

	row, err := s.storageMountRowByID(r.Context(), mountID)
	if errors.Is(err, errMountNotFound) {
		writeError(w, http.StatusNotFound, "mount_not_found", "storage mount not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to load storage mount")
		return
	}

	nextLabel := row.Label
	nextEnabled := row.Enabled
	if req.Label != nil {
		nextLabel = strings.TrimSpace(*req.Label)
		if nextLabel == "" {
			writeError(w, http.StatusBadRequest, "invalid_label", "mount label is required")
			return
		}
		if len(nextLabel) > 80 {
			writeError(w, http.StatusBadRequest, "invalid_label", "mount label must be at most 80 characters")
			return
		}
	}
	if req.Enabled != nil {
		nextEnabled = *req.Enabled
	}
	now := db.NowUTC()
	if _, err := s.db.SQL.ExecContext(r.Context(),
		"UPDATE storage_mounts SET label = ?, enabled = ?, updated_at = ? WHERE id = ?",
		nextLabel, nextEnabled, now, mountID,
	); err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to update storage mount")
		return
	}
	_ = audit.Log(r.Context(), s.db.SQL, audit.Event{
		ActorUserID: actor.UserID,
		Action:      "mount_updated",
		TargetType:  "storage_mount",
		TargetID:    mountID,
		Details:     map[string]any{"label": nextLabel, "enabled": nextEnabled},
		IPAddress:   auth.ClientIP(r),
		UserAgent:   r.UserAgent(),
	})

	views, err := s.storageMountViewsLocked(r.Context(), s.mountBusy)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"id":         mountID,
			"label":      nextLabel,
			"path":       row.Path,
			"enabled":    nextEnabled,
			"created_at": row.CreatedAt,
			"updated_at": now,
		})
		return
	}
	for _, view := range views {
		if view.ID == mountID {
			writeJSON(w, http.StatusOK, view)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": mountID, "label": nextLabel, "enabled": nextEnabled})
}

func (s *Server) handleAdminTransferMount(w http.ResponseWriter, r *http.Request) {
	s.startAdminMountJob(w, r, mountJobKindTransfer)
}

func (s *Server) handleAdminRemoveMount(w http.ResponseWriter, r *http.Request) {
	s.startAdminMountJob(w, r, mountJobKindRemove)
}

func (s *Server) startAdminMountJob(w http.ResponseWriter, r *http.Request, kind string) {
	actor, _ := auth.PrincipalFromContext(r.Context())
	mountID := r.PathValue("id")
	job, err := s.startMountJob(r.Context(), actor.UserID, mountID, kind)
	if err != nil {
		writeMountOpError(w, err)
		return
	}
	mountLabel := job.MountLabel
	s.logMountJobStart(actor.UserID, mountID, mountLabel, kind, auth.ClientIP(r), r.UserAgent())
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleAdminMountJob(w http.ResponseWriter, r *http.Request) {
	job, ok := s.mountJobByID(r.PathValue("job_id"))
	if !ok {
		writeError(w, http.StatusNotFound, "mount_job_not_found", "mount job not found")
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func writeMountOpError(w http.ResponseWriter, err error) {
	var opErr *mountOpError
	if errors.As(err, &opErr) {
		writeError(w, opErr.status, opErr.code, opErr.message)
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "mount_not_found", "storage mount not found")
		return
	}
	writeError(w, http.StatusInternalServerError, "db_error", "storage mount operation failed")
}
