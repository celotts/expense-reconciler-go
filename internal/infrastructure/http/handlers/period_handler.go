package handlers

import (
	"context"
	"net/http"
	"strconv"

	apprec "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/infrastructure/http/dto"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
)

// PeriodHandler: el API decide cierre, saldos, reverso y cierre anual;
// el front solo muestra checklist, bloqueos y reporte.
type PeriodHandler struct {
	Service apprec.PeriodService
}

func (h PeriodHandler) List(w http.ResponseWriter, r *http.Request) {
	p, paginated, ok := parsePage(w, r, map[string]string{"periodo": "", "estado": "", "fecha": ""}, "periodo", "asc")
	if !ok {
		return
	}
	if paginated {
		type pager interface {
			ListAccountingPeriodsPage(ctx context.Context, tenantID string, p shared.PageRequest) ([]rec.AccountingPeriod, int64, error)
		}
		if repo, isPager := h.Service.Repo.(pager); isPager {
			items, total, err := repo.ListAccountingPeriodsPage(r.Context(), middleware.TenantID(r.Context()), p)
			if err != nil {
				WriteError(w, err)
				return
			}
			writePage(w, items, p, total)
			return
		}
	}
	items, err := h.Service.List(r.Context(), middleware.ActorFrom(r.Context()))
	if err != nil {
		WriteError(w, err)
		return
	}
	if paginated {
		pageItems, total := slicePage(items, p)
		writePage(w, pageItems, p, total)
		return
	}
	WriteJSON(w, http.StatusOK, items)
}

func (h PeriodHandler) Open(w http.ResponseWriter, r *http.Request) {
	var req dto.PeriodRequest
	if !Decode(w, r, &req) {
		return
	}
	p, err := h.Service.Open(r.Context(), middleware.ActorFrom(r.Context()), req.PeriodYear, req.PeriodMonth)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, p)
}

func (h PeriodHandler) Report(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	rep, err := h.Service.Report(r.Context(), middleware.ActorFrom(r.Context()), id)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, rep)
}

func (h PeriodHandler) Review(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	rep, err := h.Service.Review(r.Context(), middleware.ActorFrom(r.Context()), id)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, rep)
}

func (h PeriodHandler) Close(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req dto.CloseRequest
	if !DecodeOptional(w, r, &req) {
		return
	}
	rep, err := h.Service.Close(r.Context(), middleware.ActorFrom(r.Context()), id, req.Reason, req.Override)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, rep)
}

func (h PeriodHandler) Reopen(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req dto.ReasonRequest
	if !DecodeOptional(w, r, &req) {
		return
	}
	rep, err := h.Service.Reopen(r.Context(), middleware.ActorFrom(r.Context()), id, req.Reason)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, rep)
}

func (h PeriodHandler) AnnualClose(w http.ResponseWriter, r *http.Request) {
	var req dto.AnnualCloseRequest
	if !Decode(w, r, &req) {
		return
	}
	ac, err := h.Service.AnnualClose(r.Context(), middleware.ActorFrom(r.Context()), req.Year, req.Reason)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, ac)
}

func (h PeriodHandler) CreateReversal(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req dto.ReversalRequest
	if !Decode(w, r, &req) {
		return
	}
	if req.OriginalAdjustmentID != "" && !queryIDValido(w, req.OriginalAdjustmentID, "original_adjustment_id") {
		return
	}
	adj, err := h.Service.CreateReversal(r.Context(), middleware.ActorFrom(r.Context()), id,
		req.TargetYear, req.TargetMonth, req.AmountCents, req.IVACents, req.Reason, req.OriginalAdjustmentID)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, adj)
}

func (h PeriodHandler) ListAdjustments(w http.ResponseWriter, r *http.Request) {
	year, _ := strconv.Atoi(r.URL.Query().Get("target_year"))
	month, _ := strconv.Atoi(r.URL.Query().Get("target_month"))
	p, paginated, ok := parsePage(w, r, map[string]string{"fecha": "", "monto": "", "estado": ""}, "fecha", "desc")
	if !ok {
		return
	}
	if paginated {
		type pager interface {
			ListPeriodAdjustmentsPage(ctx context.Context, tenantID string, targetYear, targetMonth int, p shared.PageRequest) ([]rec.PeriodAdjustment, int64, error)
		}
		if repo, isPager := h.Service.Repo.(pager); isPager {
			items, total, err := repo.ListPeriodAdjustmentsPage(r.Context(), middleware.TenantID(r.Context()), year, month, p)
			if err != nil {
				WriteError(w, err)
				return
			}
			writePage(w, items, p, total)
			return
		}
	}
	items, err := h.Service.ListAdjustments(r.Context(), middleware.ActorFrom(r.Context()), year, month)
	if err != nil {
		WriteError(w, err)
		return
	}
	if paginated {
		pageItems, total := slicePage(items, p)
		writePage(w, pageItems, p, total)
		return
	}
	WriteJSON(w, http.StatusOK, items)
}

func (h PeriodHandler) DecideReversal(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req dto.ApprovalRequest
	if !Decode(w, r, &req) {
		return
	}
	approve := req.Decision == "aprobado" || req.Decision == "aprobar" || req.Decision == "approved"
	if !approve && req.Decision != "rechazado" && req.Decision != "rechazar" && req.Decision != "rejected" {
		WriteError(w, shared.Validation("la decisión debe ser aprobado o rechazado"))
		return
	}
	adj, err := h.Service.DecideReversal(r.Context(), middleware.ActorFrom(r.Context()), id, approve, req.Reason)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, adj)
}
