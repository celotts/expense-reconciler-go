package handlers

import (
	"net/http"

	apprec "expense-reconciler-go/internal/application/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
)

// ApprovalHandler: bandeja «Aprobaciones pendientes», solo administrador.
// La ruta se protege con el rol admin (403 en español + auditoría para
// contador/aprobador/digitalizador/lectura) y el servicio repite la
// comprobación. Aprobar/rechazar usa los endpoints de decisión de
// siempre, también solo admin, con motivo obligatorio y auditoría.
type ApprovalHandler struct {
	Service apprec.ApprovalInboxService
}

func (h ApprovalHandler) List(w http.ResponseWriter, r *http.Request) {
	// La bandeja siempre pagina en backend (10/25/50/100 desde el front);
	// sin page/page_size se usa la primera página de 25.
	p, _, ok := parsePage(w, r, map[string]string{"fecha": "", "monto": "", "prioridad": ""}, "prioridad", "asc")
	if !ok {
		return
	}
	if p.Page == 0 {
		p = shared.PageRequest{Page: 1, PageSize: 25, Sort: "prioridad", Dir: "asc"}.Normalize()
	}
	items, total, err := h.Service.List(r.Context(), middleware.ActorFrom(r.Context()),
		r.URL.Query().Get("category"), p)
	if err != nil {
		WriteError(w, err)
		return
	}
	writePage(w, items, p, total)
}
