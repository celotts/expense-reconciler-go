package handlers

import (
	"net/http"

	domauth "expense-reconciler-go/internal/domain/auth"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
)

// SecurityHandler expone los eventos de seguridad detectados. Solo llega
// aquí contador/admin por la ruta; admin además ve intentos sin sesión
// (metadatos de ataque contra la instalación, sin datos de empresas).
type SecurityHandler struct {
	Detector *middleware.SecurityDetector
}

func (h SecurityHandler) List(w http.ResponseWriter, r *http.Request) {
	claims, ok := claimsOr401(w, r)
	if !ok {
		return
	}
	if h.Detector == nil {
		WriteJSON(w, http.StatusOK, map[string]any{"events": []any{}, "resumen": map[string]int{}})
		return
	}
	events := h.Detector.EventsFor(claims.TenantID, claims.Role == domauth.RoleAdmin, 100)
	resumen := map[string]int{"total": 0, "alta": 0, "media": 0, "baja": 0}
	for _, e := range events {
		resumen["total"] += e.Count
		resumen[e.Severity] += e.Count
	}
	WriteJSON(w, http.StatusOK, map[string]any{"events": events, "resumen": resumen})
}
