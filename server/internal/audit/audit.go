package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"

	"github.com/reelay/server/internal/db"
)

type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

type Event struct {
	ActorUserID string
	Action      string
	TargetType  string
	TargetID    string
	Details     map[string]any
	IPAddress   string
	UserAgent   string
}

// Log writes a structured audit record without ever storing secrets, tokens, or passwords.
func Log(ctx context.Context, exec Execer, ev Event) error {
	var actor any
	if ev.ActorUserID != "" {
		actor = ev.ActorUserID
	}

	detailsJSON := "{}"
	if len(ev.Details) > 0 {
		b, err := json.Marshal(ev.Details)
		if err == nil {
			detailsJSON = string(b)
		}
	}

	ua := ev.UserAgent
	if len(ua) > 512 {
		ua = ua[:512]
	}
	ip := ev.IPAddress
	if len(ip) > 128 {
		ip = ip[:128]
	}

	_, err := exec.ExecContext(ctx, `
INSERT INTO audit_logs (actor_user_id, action, target_type, target_id, details_json, ip_address, user_agent, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		actor, ev.Action, ev.TargetType, ev.TargetID, detailsJSON, ip, ua, db.NowUTC(),
	)
	if err != nil {
		slog.Error("failed to write audit log", "action", ev.Action, "err", err)
	}
	return err
}
