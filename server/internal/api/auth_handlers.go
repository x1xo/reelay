package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/reelay/server/internal/auth"
)

const refreshCookieName = "reelay_refresh"

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	// Minimal response: no version, hostname, DB path, or uptime leaks.
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleQRExchange(w http.ResponseWriter, r *http.Request) {
	ip := auth.ClientIP(r)
	if !s.authIPLimiter.Allow(ip) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many attempts, try again shortly")
		return
	}

	var req struct {
		Token      string `json:"token"`
		DeviceName string `json:"device_name"`
		AppVersion string `json:"app_version"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid json payload")
		return
	}

	pair, err := s.auth.ExchangeQRToken(r.Context(), req.Token, req.DeviceName, req.AppVersion, ip, r.UserAgent())
	if err != nil {
		switch {
		case errors.Is(err, auth.ErrInvalidQR), errors.Is(err, auth.ErrAccountDisabled):
			writeError(w, http.StatusUnauthorized, "invalid_qr", "qr code is invalid, expired, or already used")
		default:
			writeError(w, http.StatusInternalServerError, "internal_error", "authentication failed")
		}
		return
	}
	writeJSON(w, http.StatusOK, pair)
}

func (s *Server) handlePasswordLogin(w http.ResponseWriter, r *http.Request) {
	ip := auth.ClientIP(r)
	if !s.authIPLimiter.Allow(ip) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many login attempts")
		return
	}

	var req struct {
		Email         string `json:"email"`
		Password      string `json:"password"`
		DeviceName    string `json:"device_name"`
		AppVersion    string `json:"app_version"`
		CookieSession bool   `json:"cookie_session"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid json payload")
		return
	}

	acctKey := "acct:" + strings.ToLower(strings.TrimSpace(req.Email))
	if !s.authAcctLimiter.Allow(acctKey) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many login attempts for this account")
		return
	}

	pair, err := s.auth.LoginWithPassword(r.Context(), req.Email, req.Password, req.DeviceName, req.AppVersion, ip, r.UserAgent())
	if err != nil {
		if errors.Is(err, auth.ErrInvalidCredentials) {
			writeError(w, http.StatusUnauthorized, "invalid_credentials", "invalid email or password")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal_error", "login failed")
		return
	}

	if req.CookieSession {
		if err := s.auth.SetAuthCookies(w, r, pair); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "failed to create session")
			return
		}
		secure := !s.cfg.InsecureCookies || r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
		http.SetCookie(w, &http.Cookie{
			Name:     refreshCookieName,
			Value:    pair.RefreshToken,
			Path:     "/api/v1/auth",
			MaxAge:   int(s.cfg.RefreshTokenTTL.Seconds()),
			HttpOnly: true,
			Secure:   secure,
			SameSite: http.SameSiteStrictMode,
		})
		// Do not expose raw bearer tokens in JSON body when establishing an HttpOnly cookie session.
		writeJSON(w, http.StatusOK, map[string]any{
			"user":              pair.User,
			"device_id":         pair.DeviceID,
			"access_expires_at": pair.AccessExpiresAt,
		})
		return
	}

	writeJSON(w, http.StatusOK, pair)
}

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	ip := auth.ClientIP(r)
	if !s.authIPLimiter.Allow(ip) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many refresh attempts")
		return
	}

	viaCookie := false
	rawRefresh := ""
	if c, err := r.Cookie(refreshCookieName); err == nil && c.Value != "" {
		rawRefresh = c.Value
		viaCookie = true
	} else {
		var req struct {
			RefreshToken string `json:"refresh_token"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid json payload")
			return
		}
		rawRefresh = req.RefreshToken
	}

	if viaCookie {
		if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" && sfs != "none" {
			writeError(w, http.StatusForbidden, "csrf_failed", "cross-site refresh denied")
			return
		}
	}

	pair, err := s.auth.Refresh(r.Context(), rawRefresh, ip, r.UserAgent())
	if err != nil {
		if viaCookie {
			s.auth.ClearAuthCookies(w)
			s.clearRefreshCookie(w)
		}
		if errors.Is(err, auth.ErrTokenReplay) {
			writeError(w, http.StatusUnauthorized, "session_revoked", "refresh token reuse detected; device session revoked")
			return
		}
		writeError(w, http.StatusUnauthorized, "unauthorized", "invalid or expired refresh token")
		return
	}

	if viaCookie {
		if err := s.auth.SetAuthCookies(w, r, pair); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "failed to rotate session")
			return
		}
		secure := !s.cfg.InsecureCookies || r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
		http.SetCookie(w, &http.Cookie{
			Name:     refreshCookieName,
			Value:    pair.RefreshToken,
			Path:     "/api/v1/auth",
			MaxAge:   int(s.cfg.RefreshTokenTTL.Seconds()),
			HttpOnly: true,
			Secure:   secure,
			SameSite: http.SameSiteStrictMode,
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"user":              pair.User,
			"device_id":         pair.DeviceID,
			"access_expires_at": pair.AccessExpiresAt,
		})
		return
	}

	writeJSON(w, http.StatusOK, pair)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	_ = s.auth.Logout(r.Context(), p, auth.ClientIP(r), r.UserAgent())
	if p.AuthViaCookie {
		s.auth.ClearAuthCookies(w)
		s.clearRefreshCookie(w)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) clearRefreshCookie(w http.ResponseWriter) {
	secure := !s.cfg.InsecureCookies
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookieName,
		Value:    "",
		Path:     "/api/v1/auth",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var u auth.UserSummary
	var email sql.NullString
	var pwEnabled int
	var quota sql.NullInt64
	err := s.db.SQL.QueryRowContext(r.Context(), `
SELECT id, email, display_name, role, status, password_login_enabled, storage_quota_bytes
FROM users WHERE id = ?`, p.UserID).Scan(
		&u.ID, &email, &u.DisplayName, &u.Role, &u.Status, &pwEnabled, &quota,
	)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "user not found")
		return
	}
	u.Email = email.String
	u.PasswordLoginEnabled = pwEnabled == 1
	if quota.Valid {
		q := quota.Int64
		u.StorageQuotaBytes = &q
	}

	var usedBytes int64
	var itemCount int64
	_ = s.db.SQL.QueryRowContext(r.Context(),
		"SELECT COALESCE(SUM(size_bytes), 0), COUNT(1) FROM media_items WHERE user_id = ?", p.UserID,
	).Scan(&usedBytes, &itemCount)

	var deviceName string
	_ = s.db.SQL.QueryRowContext(r.Context(),
		"SELECT device_name FROM devices WHERE id = ?", p.DeviceID,
	).Scan(&deviceName)

	writeJSON(w, http.StatusOK, map[string]any{
		"user":           u,
		"device_id":      p.DeviceID,
		"device_name":    deviceName,
		"storage_used":   usedBytes,
		"media_count":    itemCount,
		"max_chunk_size": s.cfg.MaxChunkSize,
		"chunk_size":     s.cfg.DefaultChunkSize,
	})
}
