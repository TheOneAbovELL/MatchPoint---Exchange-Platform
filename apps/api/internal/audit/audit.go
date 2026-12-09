// Package audit records security relevant actions. Never pass secrets in detail.
package audit

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"matchpoint/apps/api/internal/httpx"
)

// Log writes audit events.
type Log struct {
	DB      *pgxpool.Pool
	Address func(r *http.Request) string
}

// Record stores one event; a failure is logged and does not fail the request.
func (l *Log) Record(r *http.Request, userID, action string, detail map[string]any) {
	if detail == nil {
		detail = map[string]any{}
	}
	var user *string
	if userID != "" {
		user = &userID
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
	defer cancel()
	_, err := l.DB.Exec(ctx,
		`INSERT INTO audit_events (user_id, action, detail, remote_addr, request_id) VALUES ($1, $2, $3, $4, $5)`,
		user, action, detail, l.Address(r), httpx.RequestID(r.Context()))
	if err != nil {
		slog.Warn("audit write failed", "action", action, "error", err)
	}
}
