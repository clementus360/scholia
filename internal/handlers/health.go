package handlers

import (
	"context"
	"database/sql"
	"log"
	"net/http"
	"time"

	httputil "github.com/clementus360/scholia/internal/http"
)

// HealthHandler serves the heartbeat endpoint that keeps the hosting awake.
//
// Render spins a Free web service down after 15 minutes without inbound
// traffic, and Supabase pauses a Free project after about a week without
// database activity. One scheduled GET to /healthz addresses both: the request
// is inbound traffic for Render, and the write below is database activity for
// Supabase. See docs/deploying.md, "Keeping the free tiers awake".
type HealthHandler struct {
	users *sql.DB
}

func NewHealthHandler(users *sql.DB) *HealthHandler {
	return &HealthHandler{users: users}
}

// Healthz writes the heartbeat row and reports 200, or 503 if Postgres is
// unreachable so the pinger's failure is visible rather than silent.
//
// The write is a single-row upsert, so it is safe to leave unauthenticated: the
// worst a stranger can do is rewrite one timestamp.
func (h *HealthHandler) Healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	var beatAt time.Time
	err := h.users.QueryRowContext(ctx, `
		insert into public.heartbeat (id, beat_at) values (1, now())
		on conflict (id) do update set beat_at = excluded.beat_at
		returning beat_at`).Scan(&beatAt)
	if err != nil {
		log.Printf("healthz: heartbeat write failed: %v", err)
		httputil.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	httputil.Success(w, map[string]any{"status": "ok", "beat_at": beatAt.UTC()}, http.StatusOK)
}
