package auth

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/reelay/server/internal/audit"
	"github.com/reelay/server/internal/config"
	"github.com/reelay/server/internal/db"
	"github.com/reelay/server/internal/scrypto"
)

const (
	SessionCookieName = "reelay_session"
	CSRFCookieName    = "reelay_csrf"
	CSRFHeaderName    = "X-CSRF-Token"
)

var (
	ErrUnauthorized       = errors.New("unauthorized")
	ErrForbidden          = errors.New("forbidden")
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrInvalidQR          = errors.New("invalid or expired qr token")
	ErrTokenReplay        = errors.New("refresh token replay detected")
	ErrAccountDisabled    = errors.New("account disabled")
)

type Principal struct {
	UserID       string
	Email        string
	DisplayName  string
	Role         string
	DeviceID     string
	SessionID    string
	FamilyID     string
	AuthViaCookie bool
}

type TokenPair struct {
	AccessToken      string `json:"access_token"`
	AccessExpiresAt  string `json:"access_expires_at"`
	RefreshToken     string `json:"refresh_token"`
	RefreshExpiresAt string `json:"refresh_expires_at"`
	User             UserSummary `json:"user"`
	DeviceID         string `json:"device_id"`
}

type UserSummary struct {
	ID                   string `json:"id"`
	Email                string `json:"email,omitempty"`
	DisplayName          string `json:"display_name"`
	Role                 string `json:"role"`
	Status               string `json:"status"`
	PasswordLoginEnabled bool   `json:"password_login_enabled"`
	StorageQuotaBytes    *int64 `json:"storage_quota_bytes,omitempty"`
}

type contextKey struct{}

func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, contextKey{}, p)
}

func PrincipalFromContext(ctx context.Context) (*Principal, bool) {
	p, ok := ctx.Value(contextKey{}).(*Principal)
	return p, ok && p != nil
}

type Service struct {
	db  *db.DB
	cfg config.Config
}

func NewService(database *db.DB, cfg config.Config) *Service {
	scrypto.InitDummyHash(scrypto.ArgonParams{
		MemoryKiB: cfg.ArgonMemoryKiB,
		Time:      cfg.ArgonTime,
		Threads:   cfg.ArgonThreads,
	})
	return &Service{db: database, cfg: cfg}
}

func (s *Service) ArgonParams() scrypto.ArgonParams {
	return scrypto.ArgonParams{
		MemoryKiB: s.cfg.ArgonMemoryKiB,
		Time:      s.cfg.ArgonTime,
		Threads:   s.cfg.ArgonThreads,
	}
}

// CreateInviteQRToken generates a 256-bit random one-time token, stores only its SHA-256 hash,
// and returns the raw token ONCE so the caller can encode it into a QR image.
func (s *Service) CreateInviteQRToken(ctx context.Context, userID, actorID string, ttl time.Duration, ip, ua string) (tokenID, rawToken, expiresAt string, err error) {
	if ttl < time.Minute {
		ttl = s.cfg.QRTokenTTL
	}
	if ttl > time.Hour {
		ttl = time.Hour
	}

	raw, hashHex, err := scrypto.GenerateToken(32)
	if err != nil {
		return "", "", "", err
	}
	tokenID = scrypto.NewUUID()
	now := time.Now().UTC()
	exp := now.Add(ttl)
	expiresAt = db.FormatTimeUTC(exp)

	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var status string
		if err := tx.QueryRowContext(ctx, "SELECT status FROM users WHERE id = ?", userID).Scan(&status); err != nil {
			return err
		}
		if status != "active" {
			return ErrAccountDisabled
		}
		var creator any
		if actorID != "" {
			creator = actorID
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO invite_qr_tokens (id, user_id, token_hash, expires_at, created_by, created_at)
VALUES (?, ?, ?, ?, ?, ?)`,
			tokenID, userID, hashHex, expiresAt, creator, db.FormatTimeUTC(now),
		); err != nil {
			return err
		}
		return audit.Log(ctx, tx, audit.Event{
			ActorUserID: actorID,
			Action:      "qr_token_created",
			TargetType:  "user",
			TargetID:    userID,
			Details:     map[string]any{"token_id": tokenID, "expires_at": expiresAt},
			IPAddress:   ip,
			UserAgent:   ua,
		})
	})
	if err != nil {
		return "", "", "", err
	}
	return tokenID, raw, expiresAt, nil
}

// ExchangeQRToken atomically consumes a single-use QR onboarding token inside one SQLite transaction,
// creates a device record, and issues a short-lived access token + rotating refresh token.
func (s *Service) ExchangeQRToken(ctx context.Context, rawToken, deviceName, appVersion, ip, ua string) (*TokenPair, error) {
	rawToken = strings.TrimSpace(rawToken)
	if len(rawToken) < 20 || len(rawToken) > 256 {
		_ = audit.Log(ctx, s.db.SQL, audit.Event{
			Action:     "qr_exchange_failed",
			TargetType: "invite_qr_token",
			Details:    map[string]any{"reason": "malformed"},
			IPAddress:  ip,
			UserAgent:  ua,
		})
		return nil, ErrInvalidQR
	}

	deviceName = sanitizeShort(deviceName, "Android device", 120)
	appVersion = sanitizeShort(appVersion, "", 40)
	tokenHash := scrypto.SHA256Hex(rawToken)
	now := time.Now().UTC()
	nowStr := db.FormatTimeUTC(now)

	var pair *TokenPair
	var failedReason string

	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var tokenID, userID string
		err := tx.QueryRowContext(ctx, `
SELECT id, user_id FROM invite_qr_tokens
WHERE token_hash = ? AND consumed_at IS NULL AND revoked_at IS NULL AND expires_at > ?`,
			tokenHash, nowStr,
		).Scan(&tokenID, &userID)
		if errors.Is(err, sql.ErrNoRows) {
			failedReason = "not_found_expired_or_consumed"
			return ErrInvalidQR
		}
		if err != nil {
			return err
		}

		res, err := tx.ExecContext(ctx, `
UPDATE invite_qr_tokens SET consumed_at = ?
WHERE id = ? AND consumed_at IS NULL AND revoked_at IS NULL AND expires_at > ?`,
			nowStr, tokenID, nowStr,
		)
		if err != nil {
			return err
		}
		affected, _ := res.RowsAffected()
		if affected != 1 {
			failedReason = "concurrent_replay"
			return ErrInvalidQR
		}

		user, err := getUserSummaryTx(ctx, tx, userID)
		if err != nil {
			return err
		}
		if user.Status != "active" {
			failedReason = "user_disabled"
			return ErrAccountDisabled
		}

		deviceID := scrypto.NewUUID()
		if _, err := tx.ExecContext(ctx, `
INSERT INTO devices (id, user_id, device_name, app_version, last_seen_at, created_at)
VALUES (?, ?, ?, ?, ?, ?)`,
			deviceID, user.ID, deviceName, appVersion, nowStr, nowStr,
		); err != nil {
			return err
		}

		familyID := scrypto.NewUUID()
		pair, err = s.issueSessionTx(ctx, tx, user, deviceID, familyID, now)
		if err != nil {
			return err
		}

		return audit.Log(ctx, tx, audit.Event{
			ActorUserID: user.ID,
			Action:      "qr_token_redeemed",
			TargetType:  "device",
			TargetID:    deviceID,
			Details:     map[string]any{"token_id": tokenID, "device_name": deviceName},
			IPAddress:   ip,
			UserAgent:   ua,
		})
	})

	if err != nil {
		if failedReason != "" {
			_ = audit.Log(ctx, s.db.SQL, audit.Event{
				Action:     "qr_exchange_failed",
				TargetType: "invite_qr_token",
				Details:    map[string]any{"reason": failedReason},
				IPAddress:  ip,
				UserAgent:  ua,
			})
		}
		return nil, err
	}
	return pair, nil
}

// LoginWithPassword authenticates via email + password ONLY when password_login_enabled == 1.
func (s *Service) LoginWithPassword(ctx context.Context, email, password, deviceName, appVersion, ip, ua string) (*TokenPair, error) {
	email = strings.TrimSpace(strings.ToLower(email))
	deviceName = sanitizeShort(deviceName, "Web / Android client", 120)
	appVersion = sanitizeShort(appVersion, "", 40)

	if email == "" || len(email) > 254 || len(password) == 0 || len(password) > 1024 {
		scrypto.DummyVerify(password, s.ArgonParams())
		return nil, ErrInvalidCredentials
	}

	var userID, status string
	var pwHash sql.NullString
	var pwEnabled int
	err := s.db.SQL.QueryRowContext(ctx, `
SELECT id, status, password_hash, password_login_enabled
FROM users WHERE email = ?`, email).Scan(&userID, &status, &pwHash, &pwEnabled)
	if errors.Is(err, sql.ErrNoRows) {
		scrypto.DummyVerify(password, s.ArgonParams())
		_ = audit.Log(ctx, s.db.SQL, audit.Event{
			Action:     "login_failed",
			TargetType: "user",
			Details:    map[string]any{"reason": "unknown_email", "email": email},
			IPAddress:  ip,
			UserAgent:  ua,
		})
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}

	if status != "active" || pwEnabled != 1 || !pwHash.Valid || pwHash.String == "" {
		scrypto.DummyVerify(password, s.ArgonParams())
		_ = audit.Log(ctx, s.db.SQL, audit.Event{
			ActorUserID: userID,
			Action:      "login_failed",
			TargetType:  "user",
			TargetID:    userID,
			Details:     map[string]any{"reason": "password_login_disabled_or_inactive"},
			IPAddress:   ip,
			UserAgent:   ua,
		})
		return nil, ErrInvalidCredentials
	}

	ok, err := scrypto.VerifyPassword(password, pwHash.String)
	if err != nil || !ok {
		_ = audit.Log(ctx, s.db.SQL, audit.Event{
			ActorUserID: userID,
			Action:      "login_failed",
			TargetType:  "user",
			TargetID:    userID,
			Details:     map[string]any{"reason": "bad_password"},
			IPAddress:   ip,
			UserAgent:   ua,
		})
		return nil, ErrInvalidCredentials
	}

	now := time.Now().UTC()
	nowStr := db.FormatTimeUTC(now)
	var pair *TokenPair
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		user, err := getUserSummaryTx(ctx, tx, userID)
		if err != nil {
			return err
		}
		if user.Status != "active" || !user.PasswordLoginEnabled {
			return ErrInvalidCredentials
		}

		deviceID := scrypto.NewUUID()
		if _, err := tx.ExecContext(ctx, `
INSERT INTO devices (id, user_id, device_name, app_version, last_seen_at, created_at)
VALUES (?, ?, ?, ?, ?, ?)`,
			deviceID, user.ID, deviceName, appVersion, nowStr, nowStr,
		); err != nil {
			return err
		}
		familyID := scrypto.NewUUID()
		pair, err = s.issueSessionTx(ctx, tx, user, deviceID, familyID, now)
		if err != nil {
			return err
		}
		return audit.Log(ctx, tx, audit.Event{
			ActorUserID: user.ID,
			Action:      "login_succeeded",
			TargetType:  "device",
			TargetID:    deviceID,
			Details:     map[string]any{"method": "password", "device_name": deviceName},
			IPAddress:   ip,
			UserAgent:   ua,
		})
	})
	if err != nil {
		return nil, err
	}
	return pair, nil
}

// Refresh rotates a refresh token atomically. If a previously consumed or revoked refresh token
// is presented again, the entire device session chain is revoked immediately (replay defense).
func (s *Service) Refresh(ctx context.Context, rawRefresh, ip, ua string) (*TokenPair, error) {
	rawRefresh = strings.TrimSpace(rawRefresh)
	if len(rawRefresh) < 20 || len(rawRefresh) > 256 {
		return nil, ErrUnauthorized
	}

	refreshHash := scrypto.SHA256Hex(rawRefresh)
	now := time.Now().UTC()
	nowStr := db.FormatTimeUTC(now)

	var pair *TokenPair
	var replayDetected bool
	var replayUserID, replayDeviceID, replayFamilyID string

	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var sessionID, userID, deviceID, familyID, expiresAt string
		var consumedAt, revokedAt sql.NullString
		err := tx.QueryRowContext(ctx, `
SELECT id, user_id, device_id, family_id, expires_at, consumed_at, revoked_at
FROM sessions WHERE refresh_token_hash = ?`, refreshHash).Scan(
			&sessionID, &userID, &deviceID, &familyID, &expiresAt, &consumedAt, &revokedAt,
		)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUnauthorized
		}
		if err != nil {
			return err
		}

		if consumedAt.Valid {
			// Suspicious replay! Revoke entire family and the device immediately.
			_, _ = tx.ExecContext(ctx, "UPDATE sessions SET revoked_at = COALESCE(revoked_at, ?) WHERE family_id = ?", nowStr, familyID)
			_, _ = tx.ExecContext(ctx, "UPDATE devices SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ?", nowStr, deviceID)
			replayDetected = true
			replayUserID = userID
			replayDeviceID = deviceID
			replayFamilyID = familyID
			_ = audit.Log(ctx, tx, audit.Event{
				ActorUserID: userID,
				Action:      "refresh_replay_detected",
				TargetType:  "device",
				TargetID:    deviceID,
				Details:     map[string]any{"family_id": familyID, "session_id": sessionID},
				IPAddress:   ip,
				UserAgent:   ua,
			})
			return nil // commit the revocation before returning ErrTokenReplay!
		}

		if revokedAt.Valid {
			return ErrUnauthorized
		}

		expTime, err := db.ParseTimeUTC(expiresAt)
		if err != nil || !expTime.After(now) {
			return ErrUnauthorized
		}

		var deviceRevoked sql.NullString
		if err := tx.QueryRowContext(ctx, "SELECT revoked_at FROM devices WHERE id = ?", deviceID).Scan(&deviceRevoked); err != nil {
			return ErrUnauthorized
		}
		if deviceRevoked.Valid {
			return ErrUnauthorized
		}

		user, err := getUserSummaryTx(ctx, tx, userID)
		if err != nil || user.Status != "active" {
			return ErrUnauthorized
		}

		res, err := tx.ExecContext(ctx, `
UPDATE sessions SET consumed_at = ?, last_used_at = ?
WHERE id = ? AND consumed_at IS NULL AND revoked_at IS NULL`,
			nowStr, nowStr, sessionID,
		)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrUnauthorized
		}

		_, _ = tx.ExecContext(ctx, "UPDATE devices SET last_seen_at = ? WHERE id = ?", nowStr, deviceID)
		pair, err = s.issueSessionTx(ctx, tx, user, deviceID, familyID, now)
		return err
	})

	if err != nil {
		return nil, err
	}
	if replayDetected {
		_ = replayUserID
		_ = replayDeviceID
		_ = replayFamilyID
		return nil, ErrTokenReplay
	}
	return pair, nil
}

func (s *Service) Logout(ctx context.Context, p *Principal, ip, ua string) error {
	nowStr := db.NowUTC()
	return s.db.WithTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			"UPDATE sessions SET revoked_at = COALESCE(revoked_at, ?) WHERE family_id = ? AND user_id = ?",
			nowStr, p.FamilyID, p.UserID,
		)
		if err != nil {
			return err
		}
		_, _ = tx.ExecContext(ctx,
			"UPDATE devices SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ? AND user_id = ?",
			nowStr, p.DeviceID, p.UserID,
		)
		return audit.Log(ctx, tx, audit.Event{
			ActorUserID: p.UserID,
			Action:      "logout",
			TargetType:  "device",
			TargetID:    p.DeviceID,
			IPAddress:   ip,
			UserAgent:   ua,
		})
	})
}

func (s *Service) AuthenticateRequest(ctx context.Context, r *http.Request) (*Principal, error) {
	var rawAccess string
	viaCookie := false

	authHdr := r.Header.Get("Authorization")
	if strings.HasPrefix(authHdr, "Bearer ") {
		rawAccess = strings.TrimSpace(strings.TrimPrefix(authHdr, "Bearer "))
	} else if c, err := r.Cookie(SessionCookieName); err == nil && c.Value != "" {
		rawAccess = strings.TrimSpace(c.Value)
		viaCookie = true
	}

	if len(rawAccess) < 20 || len(rawAccess) > 256 {
		return nil, ErrUnauthorized
	}

	// CSRF defense for cookie-authenticated state-changing requests.
	if viaCookie && isMutatingMethod(r.Method) {
		csrfCookie, err := r.Cookie(CSRFCookieName)
		csrfHeader := r.Header.Get(CSRFHeaderName)
		if err != nil || csrfCookie.Value == "" || csrfHeader == "" ||
			subtle.ConstantTimeCompare([]byte(csrfCookie.Value), []byte(csrfHeader)) != 1 {
			return nil, ErrForbidden
		}
		if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" && sfs != "none" {
			return nil, ErrForbidden
		}
	}

	accessHash := scrypto.SHA256Hex(rawAccess)
	nowStr := db.NowUTC()

	var p Principal
	var email sql.NullString
	var role, status, accessExp, refreshExp string
	var consumedAt, sessRevoked, devRevoked sql.NullString

	err := s.db.SQL.QueryRowContext(ctx, `
SELECT s.id, s.family_id, s.user_id, s.device_id, s.access_expires_at, s.expires_at, s.consumed_at, s.revoked_at,
       d.revoked_at, u.email, u.display_name, u.role, u.status
FROM sessions s
JOIN devices d ON d.id = s.device_id
JOIN users u ON u.id = s.user_id
WHERE s.access_token_hash = ?`, accessHash).Scan(
		&p.SessionID, &p.FamilyID, &p.UserID, &p.DeviceID, &accessExp, &refreshExp, &consumedAt, &sessRevoked,
		&devRevoked, &email, &p.DisplayName, &role, &status,
	)
	if err != nil {
		return nil, ErrUnauthorized
	}

	if sessRevoked.Valid || devRevoked.Valid || consumedAt.Valid || status != "active" {
		return nil, ErrUnauthorized
	}
	now, _ := db.ParseTimeUTC(nowStr)
	aExp, err := db.ParseTimeUTC(accessExp)
	if err != nil || !aExp.After(now) {
		return nil, ErrUnauthorized
	}
	rExp, err := db.ParseTimeUTC(refreshExp)
	if err != nil || !rExp.After(now) {
		return nil, ErrUnauthorized
	}

	p.Email = email.String
	p.Role = role
	p.AuthViaCookie = viaCookie
	return &p, nil
}

func (s *Service) issueSessionTx(ctx context.Context, tx *sql.Tx, user UserSummary, deviceID, familyID string, now time.Time) (*TokenPair, error) {
	rawAccess, accessHash, err := scrypto.GenerateToken(32)
	if err != nil {
		return nil, err
	}
	rawRefresh, refreshHash, err := scrypto.GenerateToken(32)
	if err != nil {
		return nil, err
	}
	accessExp := db.FormatTimeUTC(now.Add(s.cfg.AccessTokenTTL))
	refreshExp := db.FormatTimeUTC(now.Add(s.cfg.RefreshTokenTTL))
	nowStr := db.FormatTimeUTC(now)
	sessionID := scrypto.NewUUID()

	if _, err := tx.ExecContext(ctx, `
INSERT INTO sessions (id, user_id, device_id, family_id, access_token_hash, access_expires_at, refresh_token_hash, expires_at, last_used_at, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sessionID, user.ID, deviceID, familyID, accessHash, accessExp, refreshHash, refreshExp, nowStr, nowStr,
	); err != nil {
		return nil, fmt.Errorf("insert session: %w", err)
	}

	return &TokenPair{
		AccessToken:      rawAccess,
		AccessExpiresAt:  accessExp,
		RefreshToken:     rawRefresh,
		RefreshExpiresAt: refreshExp,
		User:             user,
		DeviceID:         deviceID,
	}, nil
}

func getUserSummaryTx(ctx context.Context, tx *sql.Tx, userID string) (UserSummary, error) {
	var u UserSummary
	var email sql.NullString
	var pwEnabled int
	var quota sql.NullInt64
	err := tx.QueryRowContext(ctx, `
SELECT id, email, display_name, role, status, password_login_enabled, storage_quota_bytes
FROM users WHERE id = ?`, userID).Scan(
		&u.ID, &email, &u.DisplayName, &u.Role, &u.Status, &pwEnabled, &quota,
	)
	if err != nil {
		return u, err
	}
	u.Email = email.String
	u.PasswordLoginEnabled = pwEnabled == 1
	if quota.Valid {
		q := quota.Int64
		u.StorageQuotaBytes = &q
	}
	return u, nil
}

func (s *Service) SetAuthCookies(w http.ResponseWriter, r *http.Request, pair *TokenPair) error {
	csrfRaw, _, err := scrypto.GenerateToken(32)
	if err != nil {
		return err
	}
	secure := !s.cfg.InsecureCookies
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		secure = true
	}
	maxAge := int(s.cfg.AccessTokenTTL.Seconds())
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    pair.AccessToken,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     CSRFCookieName,
		Value:    csrfRaw,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: false,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	})
	return nil
}

func (s *Service) ClearAuthCookies(w http.ResponseWriter) {
	secure := !s.cfg.InsecureCookies
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     CSRFCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: false,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	})
}

func isMutatingMethod(m string) bool {
	return m == http.MethodPost || m == http.MethodPut || m == http.MethodPatch || m == http.MethodDelete
}

func sanitizeShort(s, fallback string, maxLen int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, s))
	if s == "" {
		return fallback
	}
	if len(s) > maxLen {
		return s[:maxLen]
	}
	return s
}
