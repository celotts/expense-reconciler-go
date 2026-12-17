package handlers

import (
	"net/http"

	apprec "expense-reconciler-go/internal/application/reconciliation"
	"expense-reconciler-go/internal/infrastructure/http/dto"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
)

type BatchHandler struct {
	Service apprec.BatchService
}

func (h BatchHandler) List(w http.ResponseWriter, r *http.Request) {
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
	b, err := h.Service.CreateWithBalances(r.Context(), middleware.ActorFrom(r.Context()), req.FundingSourceID, req.PeriodYear, req.PeriodMonth, req.ExpectedTotalCents, nil, false, req.OpeningBalanceCents, req.StatementBalanceCents)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, b)
}

func (h BatchHandler) Get(w http.ResponseWriter, r *http.Request) {
	b, err := h.Service.Repo.GetBatch(r.Context(), middleware.TenantID(r.Context()), r.PathValue("id"))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, b)
}

func (h BatchHandler) Close(w http.ResponseWriter, r *http.Request) {
	var req dto.CloseRequest
	if r.ContentLength > 0 && !Decode(w, r, &req) {
		return
	}
	b, err := h.Service.Close(r.Context(), middleware.ActorFrom(r.Context()), r.PathValue("id"), req.Reason, req.Override)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, b)
}

func (h BatchHandler) Reopen(w http.ResponseWriter, r *http.Request) {
	var req dto.ReasonRequest
	if r.ContentLength > 0 && !Decode(w, r, &req) {
		return
	}
	b, err := h.Service.Reopen(r.Context(), middleware.ActorFrom(r.Context()), r.PathValue("id"), req.Reason)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, b)
}

func (h BatchHandler) Complementary(w http.ResponseWriter, r *http.Request) {
	b, err := h.Service.Complementary(r.Context(), middleware.ActorFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, b)
}

func (h BatchHandler) BankReconciliation(w http.ResponseWriter, r *http.Request) {
	br, err := h.Service.BankReconciliation(r.Context(), middleware.ActorFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, br)
}
