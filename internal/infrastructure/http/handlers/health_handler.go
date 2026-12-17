package handlers

import (
	"context"
	"net/http"
	"time"
)

type HealthHandler struct {
	Ping func(ctx context.Context) error
}

func (h HealthHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	status := "ok"
	code := http.StatusOK
	if h.Ping != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if err := h.Ping(ctx); err != nil {
			status, code = "error", http.StatusServiceUnavailable
		}
	}
	WriteJSON(w, code, map[string]string{"status": status, "service": "expense-reconciler-go"})
}
