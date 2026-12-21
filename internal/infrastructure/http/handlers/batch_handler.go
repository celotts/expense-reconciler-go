package handlers

import (
	"context"
	"net/http"

	apprec "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/infrastructure/http/dto"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
)

type BatchHandler struct {
	Service apprec.BatchService
}

func (h BatchHandler) List(w http.ResponseWriter, r *http.Request) {
	p, paginated, ok := parsePage(w, r, map[string]string{"fecha": "", "folio": "", "periodo": "", "estado": ""}, "fecha", "desc")
	if !ok {
		return
	}
	if paginated {
		type pager interface {
			ListBatchesPage(ctx context.Context, tenantID string, p shared.PageRequest) ([]rec.Batch, int64, error)
		}
		repo, isPager := h.Service.Repo.(pager)
		if !isPager {
			WriteError(w, shared.Validation("paginación no disponible"))
			return
		}
		items, total, err := repo.ListBatchesPage(r.Context(), middleware.TenantID(r.Context()), p)
		if err != nil {
			WriteError(w, err)
			return
		}
		writePage(w, items, p, total)
		return
	}
	items, err := h.Service.Repo.ListBatches(r.Context(), middleware.TenantID(r.Context()))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, items)
}

func (h BatchHandler) Create(w http.ResponseWriter, r *http.Request) {
	var req dto.BatchRequest
	if !Decode(w, r, &req) {
		return
	}
	if !queryIDValido(w, req.FundingSourceID, "funding_source_id") {
		return
	}
	b, err := h.Service.CreateWithBalances(r.Context(), middleware.ActorFrom(r.Context()), req.FundingSourceID, req.PeriodYear, req.PeriodMonth, req.ExpectedTotalCents, nil, false, req.OpeningBalanceCents, req.StatementBalanceCents)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, b)
}

func (h BatchHandler) Get(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	b, err := h.Service.Repo.GetBatch(r.Context(), middleware.TenantID(r.Context()), id)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, b)
}

func (h BatchHandler) Close(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req dto.CloseRequest
	if !DecodeOptional(w, r, &req) {
		return
	}
	b, err := h.Service.Close(r.Context(), middleware.ActorFrom(r.Context()), id, req.Reason, req.Override)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, b)
}

func (h BatchHandler) Reopen(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req dto.ReasonRequest
	if !DecodeOptional(w, r, &req) {
		return
	}
	b, err := h.Service.Reopen(r.Context(), middleware.ActorFrom(r.Context()), id, req.Reason)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, b)
}

func (h BatchHandler) Complementary(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	b, err := h.Service.Complementary(r.Context(), middleware.ActorFrom(r.Context()), id)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, b)
}

func (h BatchHandler) BankReconciliation(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	br, err := h.Service.BankReconciliation(r.Context(), middleware.ActorFrom(r.Context()), id)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, br)
}
