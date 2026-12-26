package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/reelay/server/internal/auth"
	"github.com/reelay/server/internal/config"
	"github.com/reelay/server/internal/db"
	"github.com/reelay/server/internal/scrypto"
	"github.com/reelay/server/internal/storage"
	"github.com/reelay/server/internal/thumbs"
	"github.com/reelay/server/internal/webadmin"
)

const maxJSONBodyBytes = 1 * 1024 * 1024 // 1 MiB

type Server struct {
	cfg    config.Config
	db     *db.DB
	auth   *auth.Service
	thumbs *thumbs.Generator

	authIPLimiter   *auth.RateLimiter
	authAcctLimiter *auth.RateLimiter
	adminLimiter    *auth.RateLimiter

	uploadMu    sync.Mutex
	uploadLocks map[string]*sync.Mutex

	storageMu        sync.Mutex
	mountBusy        map[string]bool
	activeMountJobID string
	mountJobsMu      sync.Mutex
	mountJobs        map[string]*MountJob

	mux *http.ServeMux
}

func NewServer(cfg config.Config, database *db.DB, authSvc *auth.Service, thumbGen *thumbs.Generator) *Server {
	s := &Server{
		cfg:             cfg,
		db:              database,
		auth:            authSvc,
		thumbs:          thumbGen,
		authIPLimiter:   auth.NewRateLimiter(20, 10), // 20 req/min, burst 10 per IP
		authAcctLimiter: auth.NewRateLimiter(10, 5),  // 10 req/min, burst 5 per account
		adminLimiter:    auth.NewRateLimiter(60, 20), // 60 req/min, burst 20 per IP/admin
		uploadLocks:     make(map[string]*sync.Mutex),
		mountBusy:       make(map[string]bool),
		mountJobs:       make(map[string]*MountJob),
		mux:             http.NewServeMux(),
	}
	s.routes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.securityHeaders(s.limitDefaults(s.mux))
}

func (s *Server) routes() {
	// Health (minimal, unauthenticated, no version or host leak).
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)

	// Embedded calm web admin UI (strict CSP, static assets, zero external CDNs).
	adminFS := webadmin.Handler()
	s.mux.Handle("GET /admin", http.RedirectHandler("/admin/", http.StatusFound))
	s.mux.Handle("GET /admin/{rest...}", adminFS)
	s.mux.Handle("GET /", http.RedirectHandler("/admin/", http.StatusFound))

	// Auth endpoints (rate-limited).
	s.mux.HandleFunc("POST /api/v1/auth/qr/exchange", s.handleQRExchange)
	s.mux.HandleFunc("POST /api/v1/auth/login", s.handlePasswordLogin)
	s.mux.HandleFunc("POST /api/v1/auth/refresh", s.handleRefresh)
	s.mux.Handle("POST /api/v1/auth/logout", s.requireAuth(http.HandlerFunc(s.handleLogout)))

	// Self profile.
	s.mux.Handle("GET /api/v1/me", s.requireAuth(http.HandlerFunc(s.handleMe)))

	// Chunked resumable uploads (Cloudflare Free < 100 MB compliant).
	s.mux.Handle("POST /api/v1/uploads", s.requireAuth(http.HandlerFunc(s.handleCreateUpload)))
	s.mux.Handle("GET /api/v1/uploads/{id}", s.requireAuth(http.HandlerFunc(s.handleGetUpload)))
	s.mux.Handle("PATCH /api/v1/uploads/{id}", s.requireAuth(http.HandlerFunc(s.handleUploadChunk)))
	s.mux.Handle("POST /api/v1/uploads/{id}/complete", s.requireAuth(http.HandlerFunc(s.handleCompleteUpload)))
	s.mux.Handle("DELETE /api/v1/uploads/{id}", s.requireAuth(http.HandlerFunc(s.handleAbortUpload)))

	// Media & Trash.
	s.mux.Handle("GET /api/v1/media", s.requireAuth(http.HandlerFunc(s.handleListMedia)))
	s.mux.Handle("POST /api/v1/media/check-hashes", s.requireAuth(http.HandlerFunc(s.handleCheckHashes)))
	s.mux.Handle("POST /api/v1/media/trash/bulk", s.requireAuth(http.HandlerFunc(s.handleBulkTrashMedia)))
	s.mux.Handle("POST /api/v1/media/trash/by-sha256", s.requireAuth(http.HandlerFunc(s.handleTrashBySHA256)))
	s.mux.Handle("POST /api/v1/media/trash/empty", s.requireAuth(http.HandlerFunc(s.handleEmptyTrash)))
	s.mux.Handle("POST /api/v1/media/restore/bulk", s.requireAuth(http.HandlerFunc(s.handleBulkRestoreMedia)))
	s.mux.Handle("POST /api/v1/media/delete/bulk", s.requireAuth(http.HandlerFunc(s.handleBulkDeleteMedia)))
	s.mux.Handle("GET /api/v1/media/{id}", s.requireAuth(http.HandlerFunc(s.handleGetMedia)))
	s.mux.Handle("GET /api/v1/media/{id}/original", s.requireAuth(http.HandlerFunc(s.handleServeOriginal)))
	s.mux.Handle("GET /api/v1/media/{id}/thumbnail", s.requireAuth(http.HandlerFunc(s.handleServeThumbnail)))
	s.mux.Handle("POST /api/v1/media/{id}/trash", s.requireAuth(http.HandlerFunc(s.handleTrashMedia)))
	s.mux.Handle("POST /api/v1/media/{id}/restore", s.requireAuth(http.HandlerFunc(s.handleRestoreMedia)))
	s.mux.Handle("DELETE /api/v1/media/{id}", s.requireAuth(http.HandlerFunc(s.handleDeleteMedia)))

	// Albums.
	s.mux.Handle("GET /api/v1/albums", s.requireAuth(http.HandlerFunc(s.handleListAlbums)))
	s.mux.Handle("POST /api/v1/albums", s.requireAuth(http.HandlerFunc(s.handleCreateAlbum)))
	s.mux.Handle("PATCH /api/v1/albums/{id}", s.requireAuth(http.HandlerFunc(s.handleUpdateAlbum)))
	s.mux.Handle("DELETE /api/v1/albums/{id}", s.requireAuth(http.HandlerFunc(s.handleDeleteAlbum)))
	s.mux.Handle("POST /api/v1/albums/delete/bulk", s.requireAuth(http.HandlerFunc(s.handleBulkDeleteAlbums)))
	s.mux.Handle("POST /api/v1/albums/{id}/items", s.requireAuth(http.HandlerFunc(s.handleAddAlbumItems)))
	s.mux.Handle("DELETE /api/v1/albums/{id}/items/{media_id}", s.requireAuth(http.HandlerFunc(s.handleRemoveAlbumItem)))

	// Admin endpoints (strictly admin role gated + rate-limited).
	s.mux.Handle("GET /api/v1/admin/overview", s.requireAdmin(http.HandlerFunc(s.handleAdminOverview)))
	s.mux.Handle("GET /api/v1/admin/users", s.requireAdmin(http.HandlerFunc(s.handleAdminListUsers)))
	s.mux.Handle("POST /api/v1/admin/users", s.requireAdmin(http.HandlerFunc(s.handleAdminCreateUser)))
	s.mux.Handle("GET /api/v1/admin/users/{id}", s.requireAdmin(http.HandlerFunc(s.handleAdminGetUser)))
	s.mux.Handle("PATCH /api/v1/admin/users/{id}", s.requireAdmin(http.HandlerFunc(s.handleAdminUpdateUser)))
	s.mux.Handle("DELETE /api/v1/admin/users/{id}", s.requireAdmin(http.HandlerFunc(s.handleAdminDeleteUser)))
	s.mux.Handle("POST /api/v1/admin/users/{id}/qr", s.requireAdmin(http.HandlerFunc(s.handleAdminCreateQR)))
	s.mux.Handle("DELETE /api/v1/admin/users/{id}/qr/{token_id}", s.requireAdmin(http.HandlerFunc(s.handleAdminRevokeQR)))
	s.mux.Handle("GET /api/v1/admin/users/{id}/devices", s.requireAdmin(http.HandlerFunc(s.handleAdminListDevices)))
	s.mux.Handle("POST /api/v1/admin/users/{id}/devices/{device_id}/revoke", s.requireAdmin(http.HandlerFunc(s.handleAdminRevokeDevice)))
	s.mux.Handle("GET /api/v1/admin/audit-logs", s.requireAdmin(http.HandlerFunc(s.handleAdminAuditLogs)))
	s.mux.Handle("GET /api/v1/admin/mounts", s.requireAdmin(http.HandlerFunc(s.handleAdminListMounts)))
	s.mux.Handle("POST /api/v1/admin/mounts", s.requireAdmin(http.HandlerFunc(s.handleAdminAddMount)))
	s.mux.Handle("PATCH /api/v1/admin/mounts/{id}", s.requireAdmin(http.HandlerFunc(s.handleAdminUpdateMount)))
	s.mux.Handle("POST /api/v1/admin/mounts/{id}/transfer", s.requireAdmin(http.HandlerFunc(s.handleAdminTransferMount)))
	s.mux.Handle("POST /api/v1/admin/mounts/{id}/remove", s.requireAdmin(http.HandlerFunc(s.handleAdminRemoveMount)))
	s.mux.Handle("GET /api/v1/admin/mounts/jobs/{job_id}", s.requireAdmin(http.HandlerFunc(s.handleAdminMountJob)))
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if strings.HasPrefix(r.URL.Path, "/admin") {
			h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		} else {
			h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		}
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) limitDefaults(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Panic recovery without leaking stack traces to clients.
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("panic recovered in http handler", "path", r.URL.Path, "panic", rec)
				writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := s.auth.AuthenticateRequest(r.Context(), r)
		if err != nil {
			if errors.Is(err, auth.ErrForbidden) {
				writeError(w, http.StatusForbidden, "csrf_failed", "csrf validation failed")
				return
			}
			writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
		next.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), p)))
	})
}

func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return s.requireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		if !s.adminLimiter.Allow(auth.ClientIP(r)) || !s.adminLimiter.Allow("u:"+p.UserID) {
			writeError(w, http.StatusTooManyRequests, "rate_limited", "too many requests")
			return
		}
		if p.Role != "admin" {
			writeError(w, http.StatusForbidden, "forbidden", "admin access required")
			return
		}
		next.ServeHTTP(w, r)
	}))
}

func (s *Server) getUploadLock(uploadID string) *sync.Mutex {
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	m, ok := s.uploadLocks[uploadID]
	if !ok {
		m = &sync.Mutex{}
		s.uploadLocks[uploadID] = m
	}
	return m
}

func (s *Server) releaseUploadLock(uploadID string) {
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	delete(s.uploadLocks, uploadID)
}

func (s *Server) StartCleanupLoop(ctx context.Context) {
	interval := s.cfg.CleanupInterval
	if interval < time.Minute {
		interval = 15 * time.Minute
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.CleanupExpired(ctx)
			}
		}
	}()
}

// CleanupExpired deletes expired upload_sessions, removes their partial temp files,
// purges orphaned .part files older than 24h, and prunes expired unconsumed QR tokens/sessions.
func (s *Server) CleanupExpired(ctx context.Context) {
	nowStr := db.NowUTC()
	rows, err := s.db.SQL.QueryContext(ctx,
		"SELECT id, temp_path, mount_id FROM upload_sessions WHERE expires_at <= ?", nowStr,
	)
	if err != nil {
		slog.Error("cleanup query failed", "err", err)
		return
	}
	type stale struct {
		id      string
		path    string
		mountID string
	}
	var stales []stale
	for rows.Next() {
		var st stale
		if err := rows.Scan(&st.id, &st.path, &st.mountID); err == nil {
			stales = append(stales, st)
		}
	}
	_ = rows.Close()

	for _, st := range stales {
		mu := s.getUploadLock(st.id)
		mu.Lock()
		if store, err := s.mountStoreByID(ctx, st.mountID); err == nil {
			if abs, err := store.ResolveStoredFile(store.TmpDir, st.path); err == nil {
				_ = storage.RemoveIfExists(abs)
			}
		}
		_, _ = s.db.SQL.ExecContext(ctx, "DELETE FROM upload_sessions WHERE id = ?", st.id)
		mu.Unlock()
		s.releaseUploadLock(st.id)
	}

	mounts, _ := s.storageMountRows(ctx)
	removedOrphans := 0
	for _, mount := range mounts {
		if store, err := s.openMountStoreByPath(mount.Path); err == nil {
			if n, err := store.CleanupOrphanedTempFiles(24 * time.Hour); err == nil {
				removedOrphans += n
			}
		}
	}
	if removedOrphans > 0 {
		slog.Info("cleaned orphaned temp upload files", "count", removedOrphans)
	}
	if len(stales) > 0 {
		slog.Info("cleaned expired upload sessions", "count", len(stales))
	}

	// Prune old expired QR tokens and long-expired sessions (> 7 days past expiry).
	cutoff := db.FormatTimeUTC(time.Now().UTC().Add(-7 * 24 * time.Hour))
	_, _ = s.db.SQL.ExecContext(ctx, "DELETE FROM invite_qr_tokens WHERE expires_at <= ?", cutoff)
	_, _ = s.db.SQL.ExecContext(ctx, "DELETE FROM sessions WHERE expires_at <= ?", cutoff)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]string{
			"code":    code,
			"message": message,
		},
	})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("unexpected trailing data")
	}
	return nil
}

func mustUUIDParam(w http.ResponseWriter, r *http.Request, name string) (string, bool) {
	val := strings.ToLower(strings.TrimSpace(r.PathValue(name)))
	if !scrypto.IsValidUUID(val) {
		writeError(w, http.StatusBadRequest, "invalid_id", "invalid identifier")
		return "", false
	}
	return val, true
}
