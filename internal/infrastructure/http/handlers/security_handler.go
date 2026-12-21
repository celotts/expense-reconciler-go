package handlers

import (
	"net/http"
	"strings"

	domauth "expense-reconciler-go/internal/domain/auth"
	"expense-reconciler-go/internal/domain/shared"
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
	p, paginated, ok := parsePage(w, r, map[string]string{"fecha": "", "severidad": ""}, "fecha", "desc")
	if !ok {
		return
	}
	events := h.Detector.EventsFor(claims.TenantID, claims.Role == domauth.RoleAdmin, 300)
	resumen := map[string]int{"total": 0, "alta": 0, "media": 0, "baja": 0}
	for _, e := range events {
		resumen["total"] += e.Count
		resumen[e.Severity] += e.Count
	}
	if paginated {
		if p.Query != "" {
			filtered := events[:0]
			q := strings.ToLower(p.Query)
			for _, e := range events {
				if strings.Contains(strings.ToLower(e.Type+" "+e.Message+" "+e.Path+" "+e.Severity), q) {
					filtered = append(filtered, e)
				}
			}
			events = filtered
		}
		pageItems, total := slicePage(events, p)
		WriteJSON(w, http.StatusOK, map[string]any{"items": pageItems, "events": pageItems, "resumen": resumen,
			"page": p.Page, "page_size": p.PageSize, "total": total, "total_pages": shared.TotalPages(total, p.PageSize)})
		return
	}
	if len(events) > 100 {
		events = events[:100]
	}
	WriteJSON(w, http.StatusOK, map[string]any{"events": events, "resumen": resumen})
}
