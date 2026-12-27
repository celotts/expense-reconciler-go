package handlers

import (
	"context"
	"fmt"
	"net/http"

	apprec "expense-reconciler-go/internal/application/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
)

// PilotHandler: paquete de salida completo, diagnóstico seguro y checklist
// del piloto. Rutas solo admin/contador (el contador exporta; los demás
// roles reciben 403 auditado en server.go). Empresa siempre del token.
type PilotHandler struct {
	Service apprec.PilotPackageService
	Audit   func(ctx context.Context, tenantID, actorID, actorName, action, summary string)
}

func (h PilotHandler) Package(w http.ResponseWriter, r *http.Request) {
	batchID := r.URL.Query().Get("batch_id")
	if !queryIDValido(w, batchID, "batch_id") {
		return
	}
	actor := middleware.ActorFrom(r.Context())
	name, data, summary, err := h.Service.BuildPackage(r.Context(), actor.TenantID, batchID)
	if err != nil {
		if h.Audit != nil {
			h.Audit(r.Context(), actor.TenantID, actor.ID, actor.Name, "paquete_salida_rechazado",
				fmt.Sprintf("%s intentó descargar el paquete de salida y fue rechazado: %s", actor.Name, err.Error()))
		}
		WriteError(w, err)
		return
	}
	if h.Audit != nil {
		alcance := "empresa completa"
		if summary.Alcance == "lote" {
			alcance = "lote " + summary.LoteFolio
		}
		h.Audit(r.Context(), actor.TenantID, actor.ID, actor.Name, "paquete_salida_descargado",
			fmt.Sprintf("%s descargó el paquete de salida (%s): %d comprobantes, %d originales, %d excluidos con motivo, incompleto=%v.",
				actor.Name, alcance, summary.Documentos, summary.Originales, summary.Excluidos, summary.Incompleto))
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.zip"`, name))
	w.Header().Set("Content-Length", fmt.Sprint(len(data)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (h PilotHandler) Diagnostics(w http.ResponseWriter, r *http.Request) {
	actor := middleware.ActorFrom(r.Context())
	diag, err := h.Service.Diagnostics(r.Context(), actor.TenantID)
	if err != nil {
		WriteError(w, err)
		return
	}
	if r.URL.Query().Get("format") == "txt" {
		if h.Audit != nil {
			h.Audit(r.Context(), actor.TenantID, actor.ID, actor.Name, "diagnostico_descargado",
				fmt.Sprintf("%s descargó el diagnóstico seguro para soporte (sin secretos).", actor.Name))
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="diagnostico-seguro.txt"`)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(diag.Text()))
		return
	}
	if f := r.URL.Query().Get("format"); f != "" && f != "json" {
		WriteError(w, shared.Validation("el formato debe ser json o txt"))
		return
	}
	WriteJSON(w, http.StatusOK, diag)
}

func (h PilotHandler) Checklist(w http.ResponseWriter, r *http.Request) {
	actor := middleware.ActorFrom(r.Context())
	items, err := h.Service.Checklist(r.Context(), actor.TenantID)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}
