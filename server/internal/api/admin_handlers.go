package api

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/reelay/server/internal/audit"
	"github.com/reelay/server/internal/auth"
	"github.com/reelay/server/internal/db"
	"github.com/reelay/server/internal/scrypto"
	"github.com/reelay/server/internal/storage"
)

type AdminUserView struct {
	ID                   string `json:"id"`
	Email                string `json:"email,omitempty"`
	DisplayName          string `json:"display_name"`
	Role                 string `json:"role"`
	Status               string `json:"status"`
	PasswordLoginEnabled bool   `json:"password_login_enabled"`
	StorageQuotaBytes    *int64 `json:"storage_quota_bytes,omitempty"`
	StorageUsedBytes     int64  `json:"storage_used_bytes"`
	MediaCount           int64  `json:"media_count"`
	ActiveDeviceCount    int64  `json:"active_device_count"`
	CreatedAt            string `json:"created_at"`
	UpdatedAt            string `json:"updated_at"`
}

func (s *Server) handleAdminOverview(w http.ResponseWriter, r *http.Request) {
	var userCount, activeUsers, mediaCount, trashedCount, totalBytes, activeUploads, activeDevices int64
	_ = s.db.SQL.QueryRowContext(r.Context(), "SELECT COUNT(1), COALESCE(SUM(CASE WHEN status='active' THEN 1 ELSE 0 END), 0) FROM users").Scan(&userCount, &activeUsers)
	_ = s.db.SQL.QueryRowContext(r.Context(), "SELECT COUNT(1), COALESCE(SUM(CASE WHEN trashed_at IS NOT NULL THEN 1 ELSE 0 END), 0), COALESCE(SUM(size_bytes), 0) FROM media_items").Scan(&mediaCount, &trashedCount, &totalBytes)
	_ = s.db.SQL.QueryRowContext(r.Context(), "SELECT COUNT(1) FROM upload_sessions WHERE expires_at > ?", db.NowUTC()).Scan(&activeUploads)
	_ = s.db.SQL.QueryRowContext(r.Context(), "SELECT COUNT(1) FROM devices WHERE revoked_at IS NULL").Scan(&activeDevices)

	mounts, err := s.storageMountViews(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to load storage mounts")
		return
	}
	onlineMounts := 0
	for _, mount := range mounts {
		if mount.Online {
			onlineMounts++
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"users_total":           userCount,
		"users_active":          activeUsers,
		"media_total":           mediaCount,
		"media_trashed":         trashedCount,
		"storage_used":          totalBytes,
		"active_uploads":        activeUploads,
		"active_devices":        activeDevices,
		"disk":                  aggregateMountDisk(mounts),
		"storage_mounts":        len(mounts),
		"storage_mounts_online": onlineMounts,
	})
}

func (s *Server) handleAdminListUsers(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.SQL.QueryContext(r.Context(), `
SELECT u.id, u.email, u.display_name, u.role, u.status, u.password_login_enabled,
       u.storage_quota_bytes, u.created_at, u.updated_at,
       (SELECT COALESCE(SUM(m.size_bytes), 0) FROM media_items m WHERE m.user_id = u.id) AS used_bytes,
       (SELECT COUNT(1) FROM media_items m WHERE m.user_id = u.id) AS media_count,
       (SELECT COUNT(1) FROM devices d WHERE d.user_id = u.id AND d.revoked_at IS NULL) AS device_count
FROM users u
ORDER BY u.created_at ASC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to list users")
		return
	}
	defer rows.Close()

	users := make([]AdminUserView, 0)
	for rows.Next() {
		var u AdminUserView
		var email sql.NullString
		var pwEnabled int
		var quota sql.NullInt64
		if err := rows.Scan(
			&u.ID, &email, &u.DisplayName, &u.Role, &u.Status, &pwEnabled,
			&quota, &u.CreatedAt, &u.UpdatedAt,
			&u.StorageUsedBytes, &u.MediaCount, &u.ActiveDeviceCount,
		); err != nil {
			writeError(w, http.StatusInternalServerError, "db_error", "failed to scan user")
			return
		}
		u.Email = email.String
		u.PasswordLoginEnabled = pwEnabled == 1
		if quota.Valid {
			q := quota.Int64
			u.StorageQuotaBytes = &q
		}
		users = append(users, u)
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

func (s *Server) handleAdminCreateUser(w http.ResponseWriter, r *http.Request) {
	actor, _ := auth.PrincipalFromContext(r.Context())
	var req struct {
		Email                string `json:"email"`
		DisplayName          string `json:"display_name"`
		Role                 string `json:"role"`
		Password             string `json:"password"`
		PasswordLoginEnabled bool   `json:"password_login_enabled"`
		StorageQuotaBytes    *int64 `json:"storage_quota_bytes"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid json payload")
		return
	}

	displayName := strings.TrimSpace(req.DisplayName)
	if displayName == "" || len(displayName) > 80 {
		writeError(w, http.StatusBadRequest, "invalid_name", "display_name must be 1 to 80 characters")
		return
	}
	role := strings.ToLower(strings.TrimSpace(req.Role))
	if role == "" {
		role = "user"
	}
	if role != "user" && role != "admin" {
		writeError(w, http.StatusBadRequest, "invalid_role", "role must be 'user' or 'admin'")
		return
	}

	var emailArg any
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email != "" {
		if len(email) > 254 || !strings.Contains(email, "@") {
			writeError(w, http.StatusBadRequest, "invalid_email", "invalid email address")
			return
		}
		emailArg = email
	}

	if req.StorageQuotaBytes != nil && *req.StorageQuotaBytes < 0 {
		writeError(w, http.StatusBadRequest, "invalid_quota", "storage_quota_bytes must be non-negative")
		return
	}

	var pwHashArg any
	pwEnabled := 0
	if req.Password != "" {
		if len(req.Password) < 10 {
			writeError(w, http.StatusBadRequest, "weak_password", "password must be at least 10 characters")
			return
		}
		hash, err := scrypto.HashPassword(req.Password, s.auth.ArgonParams())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "crypto_error", "failed to hash password")
			return
		}
		pwHashArg = hash
		if req.PasswordLoginEnabled {
			if email == "" {
				writeError(w, http.StatusBadRequest, "email_required", "email is required when password login is enabled")
				return
			}
			pwEnabled = 1
		}
	} else if req.PasswordLoginEnabled {
		writeError(w, http.StatusBadRequest, "password_required", "password is required when password_login_enabled is true")
		return
	}

	userID := scrypto.NewUUID()
	nowStr := db.NowUTC()
	var quotaArg any
	if req.StorageQuotaBytes != nil {
		quotaArg = *req.StorageQuotaBytes
	}

	err := s.db.WithTx(r.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(r.Context(), `
INSERT INTO users (id, email, display_name, role, password_hash, password_login_enabled, status, storage_quota_bytes, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, 'active', ?, ?, ?)`,
			userID, emailArg, displayName, role, pwHashArg, pwEnabled, quotaArg, nowStr, nowStr,
		)
		if err != nil {
			return err
		}
		return audit.Log(r.Context(), tx, audit.Event{
			ActorUserID: actor.UserID,
			Action:      "user_created",
			TargetType:  "user",
			TargetID:    userID,
			Details:     map[string]any{"role": role, "password_login_enabled": pwEnabled == 1},
			IPAddress:   auth.ClientIP(r),
			UserAgent:   r.UserAgent(),
		})
	})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeError(w, http.StatusConflict, "email_exists", "a user with this email already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "db_error", "failed to create user")
		return
	}

	view, _ := s.getAdminUserView(r.Context(), userID)
	writeJSON(w, http.StatusCreated, view)
}

func (s *Server) handleAdminGetUser(w http.ResponseWriter, r *http.Request) {
	userID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}
	view, found := s.getAdminUserView(r.Context(), userID)
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "user not found")
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleAdminUpdateUser(w http.ResponseWriter, r *http.Request) {
	actor, _ := auth.PrincipalFromContext(r.Context())
	userID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}

	var req struct {
		DisplayName          *string `json:"display_name"`
		Email                *string `json:"email"`
		Role                 *string `json:"role"`
		Status               *string `json:"status"`
		PasswordLoginEnabled *bool   `json:"password_login_enabled"`
		NewPassword          *string `json:"new_password"`
		StorageQuotaBytes    *int64  `json:"storage_quota_bytes"`
		ClearQuota           bool    `json:"clear_quota"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid json payload")
		return
	}

	var newPWHash string
	if req.NewPassword != nil {
		if len(*req.NewPassword) < 10 {
			writeError(w, http.StatusBadRequest, "weak_password", "new_password must be at least 10 characters")
			return
		}
		h, err := scrypto.HashPassword(*req.NewPassword, s.auth.ArgonParams())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "crypto_error", "failed to hash password")
			return
		}
		newPWHash = h
	}

	nowStr := db.NowUTC()
	var updateErr error
	var statusCode int
	var errCode, errMsg string

	err := s.db.WithTx(r.Context(), func(tx *sql.Tx) error {
		var curRole, curStatus string
		var curEmail, curPWHash sql.NullString
		var curDisplay string
		var curPWEnabled int
		var curQuota sql.NullInt64
		err := tx.QueryRowContext(r.Context(), `
SELECT email, display_name, role, status, password_hash, password_login_enabled, storage_quota_bytes
FROM users WHERE id = ?`, userID).Scan(
			&curEmail, &curDisplay, &curRole, &curStatus, &curPWHash, &curPWEnabled, &curQuota,
		)
		if errors.Is(err, sql.ErrNoRows) {
			statusCode, errCode, errMsg = http.StatusNotFound, "not_found", "user not found"
			return nil
		}
		if err != nil {
			return err
		}

		nextDisplay := curDisplay
		if req.DisplayName != nil {
			d := strings.TrimSpace(*req.DisplayName)
			if d == "" || len(d) > 80 {
				statusCode, errCode, errMsg = http.StatusBadRequest, "invalid_name", "invalid display_name"
				return nil
			}
			nextDisplay = d
		}
		nextEmail := curEmail
		if req.Email != nil {
			e := strings.ToLower(strings.TrimSpace(*req.Email))
			if e == "" {
				nextEmail = sql.NullString{}
			} else if !strings.Contains(e, "@") || len(e) > 254 {
				statusCode, errCode, errMsg = http.StatusBadRequest, "invalid_email", "invalid email"
				return nil
			} else {
				nextEmail = sql.NullString{String: e, Valid: true}
			}
		}

		nextRole := curRole
		if req.Role != nil {
			nr := strings.ToLower(strings.TrimSpace(*req.Role))
			if nr != "admin" && nr != "user" {
				statusCode, errCode, errMsg = http.StatusBadRequest, "invalid_role", "invalid role"
				return nil
			}
			nextRole = nr
		}
		nextStatus := curStatus
		if req.Status != nil {
			ns := strings.ToLower(strings.TrimSpace(*req.Status))
			if ns != "active" && ns != "disabled" {
				statusCode, errCode, errMsg = http.StatusBadRequest, "invalid_status", "invalid status"
				return nil
			}
			nextStatus = ns
		}

		// Prevent locking out the server by disabling or demoting the last active admin.
		if curRole == "admin" && curStatus == "active" && (nextRole != "admin" || nextStatus != "active") {
			var otherAdmins int
			_ = tx.QueryRowContext(r.Context(),
				"SELECT COUNT(1) FROM users WHERE role = 'admin' AND status = 'active' AND id != ?", userID,
			).Scan(&otherAdmins)
			if otherAdmins == 0 {
				statusCode, errCode, errMsg = http.StatusConflict, "last_admin", "cannot disable or demote the last active admin"
				return nil
			}
		}

		nextPWHash := curPWHash
		if newPWHash != "" {
			nextPWHash = sql.NullString{String: newPWHash, Valid: true}
		}
		nextPWEnabled := curPWEnabled
		if req.PasswordLoginEnabled != nil {
			if *req.PasswordLoginEnabled {
				if !nextEmail.Valid || !nextPWHash.Valid || nextPWHash.String == "" {
					statusCode, errCode, errMsg = http.StatusBadRequest, "missing_credentials", "email and password are required to enable password login"
					return nil
				}
				nextPWEnabled = 1
			} else {
				nextPWEnabled = 0
			}
		}

		nextQuota := curQuota
		if req.ClearQuota {
			nextQuota = sql.NullInt64{}
		} else if req.StorageQuotaBytes != nil {
			if *req.StorageQuotaBytes < 0 {
				statusCode, errCode, errMsg = http.StatusBadRequest, "invalid_quota", "quota must be non-negative"
				return nil
			}
			nextQuota = sql.NullInt64{Int64: *req.StorageQuotaBytes, Valid: true}
		}

		_, err = tx.ExecContext(r.Context(), `
UPDATE users
SET email = ?, display_name = ?, role = ?, status = ?, password_hash = ?,
    password_login_enabled = ?, storage_quota_bytes = ?, updated_at = ?
WHERE id = ?`,
			nextEmail, nextDisplay, nextRole, nextStatus, nextPWHash, nextPWEnabled, nextQuota, nowStr, userID,
		)
		if err != nil {
			updateErr = err
			return err
		}

		// Revoke all sessions & unconsumed QR codes immediately if user is disabled.
		if nextStatus == "disabled" {
			_, _ = tx.ExecContext(r.Context(), "UPDATE sessions SET revoked_at = COALESCE(revoked_at, ?) WHERE user_id = ?", nowStr, userID)
			_, _ = tx.ExecContext(r.Context(), "UPDATE devices SET revoked_at = COALESCE(revoked_at, ?) WHERE user_id = ?", nowStr, userID)
			_, _ = tx.ExecContext(r.Context(), "UPDATE invite_qr_tokens SET revoked_at = COALESCE(revoked_at, ?) WHERE user_id = ? AND consumed_at IS NULL", nowStr, userID)
		}

		changes := map[string]any{}
		if nextRole != curRole {
			changes["role"] = nextRole
		}
		if nextStatus != curStatus {
			changes["status"] = nextStatus
		}
		if nextPWEnabled != curPWEnabled {
			changes["password_login_enabled"] = nextPWEnabled == 1
		}
		if newPWHash != "" {
			changes["password_reset"] = true
		}

		action := "user_updated"
		if nextRole != curRole {
			action = "user_role_changed"
		}
		return audit.Log(r.Context(), tx, audit.Event{
			ActorUserID: actor.UserID,
			Action:      action,
			TargetType:  "user",
			TargetID:    userID,
			Details:     changes,
			IPAddress:   auth.ClientIP(r),
			UserAgent:   r.UserAgent(),
		})
	})
	if err != nil || updateErr != nil {
		if updateErr != nil && strings.Contains(strings.ToLower(updateErr.Error()), "unique") {
			writeError(w, http.StatusConflict, "email_exists", "email already in use")
			return
		}
		writeError(w, http.StatusInternalServerError, "db_error", "failed to update user")
		return
	}
	if statusCode != 0 {
		writeError(w, statusCode, errCode, errMsg)
		return
	}

	view, _ := s.getAdminUserView(r.Context(), userID)
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleAdminDeleteUser(w http.ResponseWriter, r *http.Request) {
	actor, _ := auth.PrincipalFromContext(r.Context())
	userID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}
	if userID == actor.UserID {
		writeError(w, http.StatusConflict, "cannot_delete_self", "cannot delete your own admin account")
		return
	}

	var statusCode int
	var errCode, errMsg string
	type tempFileRef struct {
		path    string
		mountID string
	}
	var temps []tempFileRef
	err := s.db.WithTx(r.Context(), func(tx *sql.Tx) error {
		var role, status string
		if err := tx.QueryRowContext(r.Context(), "SELECT role, status FROM users WHERE id = ?", userID).Scan(&role, &status); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				statusCode, errCode, errMsg = http.StatusNotFound, "not_found", "user not found"
				return nil
			}
			return err
		}
		if role == "admin" && status == "active" {
			var otherAdmins int
			_ = tx.QueryRowContext(r.Context(),
				"SELECT COUNT(1) FROM users WHERE role = 'admin' AND status = 'active' AND id != ?", userID,
			).Scan(&otherAdmins)
			if otherAdmins == 0 {
				statusCode, errCode, errMsg = http.StatusConflict, "last_admin", "cannot delete last active admin"
				return nil
			}
		}

		// Remember temp files owned by this user so they can be removed after commit.
		rows, _ := tx.QueryContext(r.Context(), "SELECT temp_path, mount_id FROM upload_sessions WHERE user_id = ?", userID)
		for rows != nil && rows.Next() {
			var ref tempFileRef
			if err := rows.Scan(&ref.path, &ref.mountID); err == nil {
				temps = append(temps, ref)
			}
		}
		if rows != nil {
			_ = rows.Close()
		}

		if _, err := tx.ExecContext(r.Context(), "DELETE FROM users WHERE id = ?", userID); err != nil {
			return err
		}

		return audit.Log(r.Context(), tx, audit.Event{
			ActorUserID: actor.UserID,
			Action:      "user_deleted",
			TargetType:  "user",
			TargetID:    userID,
			IPAddress:   auth.ClientIP(r),
			UserAgent:   r.UserAgent(),
		})
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to delete user")
		return
	}
	if statusCode != 0 {
		writeError(w, statusCode, errCode, errMsg)
		return
	}

	for _, ref := range temps {
		if store, err := s.mountStoreByID(r.Context(), ref.mountID); err == nil {
			if abs, err := store.ResolveStoredFile(store.TmpDir, ref.path); err == nil {
				_ = storage.RemoveIfExists(abs)
			}
		}
	}
	if mounts, err := s.storageMountRows(r.Context()); err == nil {
		for _, mount := range mounts {
			if store, err := s.openMountStoreByPath(mount.Path); err == nil {
				store.RemoveUserDirs(userID)
			}
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAdminCreateQR(w http.ResponseWriter, r *http.Request) {
	actor, _ := auth.PrincipalFromContext(r.Context())
	userID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}

	var req struct {
		TTLSeconds int `json:"ttl_seconds"`
	}
	if r.Body != nil && r.ContentLength > 0 {
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid json payload")
			return
		}
	}

	ttl := s.cfg.QRTokenTTL
	if req.TTLSeconds > 0 {
		if req.TTLSeconds < 60 || req.TTLSeconds > 3600 {
			writeError(w, http.StatusBadRequest, "invalid_ttl", "ttl_seconds must be between 60 and 3600")
			return
		}
		ttl = time.Duration(req.TTLSeconds) * time.Second
	}

	serverURL := s.cfg.PublicBaseURL
	if serverURL == "" {
		scheme := "https"
		if s.cfg.InsecureCookies && r.TLS == nil && !strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "http"
		}
		serverURL = scheme + "://" + r.Host
	}

	tokenID, rawToken, expiresAt, err := s.auth.CreateInviteQRToken(
		r.Context(), userID, actor.UserID, ttl, auth.ClientIP(r), r.UserAgent(),
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "not_found", "user not found")
			return
		}
		if errors.Is(err, auth.ErrAccountDisabled) {
			writeError(w, http.StatusConflict, "user_disabled", "cannot issue qr token for disabled user")
			return
		}
		writeError(w, http.StatusInternalServerError, "db_error", "failed to issue qr token")
		return
	}

	payloadBytes, _ := json.Marshal(map[string]any{
		"v":      1,
		"server": serverURL,
		"token":  rawToken,
	})
	payloadStr := string(payloadBytes)

	pngBytes, err := qrcode.Encode(payloadStr, qrcode.Medium, 320)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "qr_error", "failed to render qr code")
		return
	}

	if strings.Contains(r.Header.Get("Accept"), "image/png") {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-QR-Token-ID", tokenID)
		w.Header().Set("X-QR-Expires-At", expiresAt)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write(pngBytes)
		return
	}

	// Returned ONCE; only the SHA-256 hash is stored in SQLite.
	writeJSON(w, http.StatusCreated, map[string]any{
		"token_id":      tokenID,
		"user_id":       userID,
		"server_url":    serverURL,
		"expires_at":    expiresAt,
		"payload":       payloadStr,
		"qr_png_base64": base64.StdEncoding.EncodeToString(pngBytes),
	})
}

func (s *Server) handleAdminRevokeQR(w http.ResponseWriter, r *http.Request) {
	actor, _ := auth.PrincipalFromContext(r.Context())
	userID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}
	tokenID, ok := mustUUIDParam(w, r, "token_id")
	if !ok {
		return
	}
	nowStr := db.NowUTC()
	res, err := s.db.SQL.ExecContext(r.Context(),
		"UPDATE invite_qr_tokens SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ? AND user_id = ? AND consumed_at IS NULL",
		nowStr, tokenID, userID,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to revoke qr token")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeError(w, http.StatusNotFound, "not_found", "active qr token not found")
		return
	}
	_ = audit.Log(r.Context(), s.db.SQL, audit.Event{
		ActorUserID: actor.UserID,
		Action:      "qr_token_revoked",
		TargetType:  "invite_qr_token",
		TargetID:    tokenID,
		IPAddress:   auth.ClientIP(r),
		UserAgent:   r.UserAgent(),
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAdminListDevices(w http.ResponseWriter, r *http.Request) {
	userID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}
	rows, err := s.db.SQL.QueryContext(r.Context(), `
SELECT id, device_name, app_version, last_seen_at, revoked_at, created_at
FROM devices WHERE user_id = ?
ORDER BY created_at DESC`, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to list devices")
		return
	}
	defer rows.Close()

	type deviceView struct {
		ID         string  `json:"id"`
		DeviceName string  `json:"device_name"`
		AppVersion string  `json:"app_version"`
		LastSeenAt string  `json:"last_seen_at"`
		RevokedAt  *string `json:"revoked_at,omitempty"`
		CreatedAt  string  `json:"created_at"`
	}
	devices := make([]deviceView, 0)
	for rows.Next() {
		var d deviceView
		var rev sql.NullString
		if err := rows.Scan(&d.ID, &d.DeviceName, &d.AppVersion, &d.LastSeenAt, &rev, &d.CreatedAt); err != nil {
			writeError(w, http.StatusInternalServerError, "db_error", "failed to scan device")
			return
		}
		if rev.Valid {
			v := rev.String
			d.RevokedAt = &v
		}
		devices = append(devices, d)
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": devices})
}

func (s *Server) handleAdminRevokeDevice(w http.ResponseWriter, r *http.Request) {
	actor, _ := auth.PrincipalFromContext(r.Context())
	userID, ok := mustUUIDParam(w, r, "id")
	if !ok {
		return
	}
	deviceID, ok := mustUUIDParam(w, r, "device_id")
	if !ok {
		return
	}
	nowStr := db.NowUTC()

	var notFound bool
	err := s.db.WithTx(r.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(r.Context(),
			"UPDATE devices SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ? AND user_id = ?",
			nowStr, deviceID, userID,
		)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			notFound = true
			return nil
		}
		if _, err := tx.ExecContext(r.Context(),
			"UPDATE sessions SET revoked_at = COALESCE(revoked_at, ?) WHERE device_id = ? AND user_id = ?",
			nowStr, deviceID, userID,
		); err != nil {
			return err
		}
		return audit.Log(r.Context(), tx, audit.Event{
			ActorUserID: actor.UserID,
			Action:      "device_revoked",
			TargetType:  "device",
			TargetID:    deviceID,
			Details:     map[string]any{"user_id": userID},
			IPAddress:   auth.ClientIP(r),
			UserAgent:   r.UserAgent(),
		})
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to revoke device")
		return
	}
	if notFound {
		writeError(w, http.StatusNotFound, "not_found", "device not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAdminAuditLogs(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if l := r.URL.Query().Get("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}

	rows, err := s.db.SQL.QueryContext(r.Context(), `
SELECT a.id, a.actor_user_id, COALESCE(u.display_name, ''), a.action, a.target_type, a.target_id,
       a.details_json, a.ip_address, a.user_agent, a.created_at
FROM audit_logs a
LEFT JOIN users u ON u.id = a.actor_user_id
ORDER BY a.id DESC
LIMIT ?`, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", "failed to query audit logs")
		return
	}
	defer rows.Close()

	type logView struct {
		ID          int64           `json:"id"`
		ActorUserID *string         `json:"actor_user_id,omitempty"`
		ActorName   string          `json:"actor_name,omitempty"`
		Action      string          `json:"action"`
		TargetType  string          `json:"target_type"`
		TargetID    string          `json:"target_id"`
		Details     json.RawMessage `json:"details"`
		IPAddress   string          `json:"ip_address"`
		UserAgent   string          `json:"user_agent"`
		CreatedAt   string          `json:"created_at"`
	}
	logs := make([]logView, 0)
	for rows.Next() {
		var l logView
		var actor sql.NullString
		var details string
		if err := rows.Scan(
			&l.ID, &actor, &l.ActorName, &l.Action, &l.TargetType, &l.TargetID,
			&details, &l.IPAddress, &l.UserAgent, &l.CreatedAt,
		); err != nil {
			writeError(w, http.StatusInternalServerError, "db_error", "failed to scan audit log")
			return
		}
		if actor.Valid {
			a := actor.String
			l.ActorUserID = &a
		}
		if json.Valid([]byte(details)) {
			l.Details = json.RawMessage(details)
		} else {
			l.Details = json.RawMessage("{}")
		}
		logs = append(logs, l)
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": logs})
}

func (s *Server) getAdminUserView(ctx context.Context, userID string) (AdminUserView, bool) {
	var u AdminUserView
	var email sql.NullString
	var pwEnabled int
	var quota sql.NullInt64
	err := s.db.SQL.QueryRowContext(ctx, `
SELECT u.id, u.email, u.display_name, u.role, u.status, u.password_login_enabled,
       u.storage_quota_bytes, u.created_at, u.updated_at,
       (SELECT COALESCE(SUM(m.size_bytes), 0) FROM media_items m WHERE m.user_id = u.id) AS used_bytes,
       (SELECT COUNT(1) FROM media_items m WHERE m.user_id = u.id) AS media_count,
       (SELECT COUNT(1) FROM devices d WHERE d.user_id = u.id AND d.revoked_at IS NULL) AS device_count
FROM users u
WHERE u.id = ?`, userID).Scan(
		&u.ID, &email, &u.DisplayName, &u.Role, &u.Status, &pwEnabled,
		&quota, &u.CreatedAt, &u.UpdatedAt,
		&u.StorageUsedBytes, &u.MediaCount, &u.ActiveDeviceCount,
	)
	if err != nil {
		return AdminUserView{}, false
	}
	u.Email = email.String
	u.PasswordLoginEnabled = pwEnabled == 1
	if quota.Valid {
		q := quota.Int64
		u.StorageQuotaBytes = &q
	}
	return u, true
}
