package handlers

import (
	"context"
	"net/http"

	apprec "expense-reconciler-go/internal/application/reconciliation"
	"expense-reconciler-go/internal/infrastructure/http/dto"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
)

// OperationHandler: onboarding guiado (todos los roles, estado real),
// resumen/recordatorios (admin+contador; contador prepara, no decide) y
// lote seguro de aprobación (solo admin, ver OperationService).
type OperationHandler struct {
	Service apprec.OperationService
	Decide  func(ctx context.Context, a apprec.Actor, documentID, reason string, expectedTotalCents *int64) error
}

// ApprovalDecisionRequest arma la decisión individual «aprobado» con la
// foto del total/estado que vio el administrador, para el lote seguro.
func ApprovalDecisionRequest(reason string, expectedTotalCents *int64) dto.ApprovalRequest {
	return dto.ApprovalRequest{Decision: "aprobado", Reason: reason,
		ExpectedTotalCents: expectedTotalCents, ExpectedApprovalStatus: "pendiente"}
}

func (h OperationHandler) Checklist(w http.ResponseWriter, r *http.Request) {
	out, err := h.Service.Checklist(r.Context(), middleware.ActorFrom(r.Context()))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

func (h OperationHandler) Summary(w http.ResponseWriter, r *http.Request) {
	out, err := h.Service.Summary(r.Context(), middleware.ActorFrom(r.Context()))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

func (h OperationHandler) BatchApprove(w http.ResponseWriter, r *http.Request) {
	var req dto.BatchApprovalRequest
	if !Decode(w, r, &req) {
		return
	}
	items := make([]apprec.BatchApprovalItem, 0, len(req.Items))
	for _, it := range req.Items {
		if !validIDShape(it.DocumentID) {
			WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "un comprobante del lote no tiene formato válido; recarga la bandeja"})
			return
		}
		items = append(items, apprec.BatchApprovalItem{DocumentID: it.DocumentID, ExpectedTotalCents: it.ExpectedTotalCents})
	}
	results, err := h.Service.BatchApprove(r.Context(), middleware.ActorFrom(r.Context()), items, req.Reason, h.Decide)
	if err != nil {
		if len(results) > 0 {
			// Lote no aplicado o detenido: se devuelve el detalle por
			// fila junto al error, nunca un éxito parcial silencioso.
			WriteJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "results": results})
			return
		}
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"results": results})
}
