package handlers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	apprec "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/infrastructure/http/dto"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
)

type TransactionHandler struct {
	Service apprec.IngestionService
	Audit   func(ctx context.Context, tenantID, actorID, actorName, action, summary string)
}

func (h TransactionHandler) List(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if !queryIDValido(w, q.Get("batch_id"), "batch_id") {
		return
	}
	if len(q.Get("status")) > 40 {
		WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "el filtro de estado es demasiado largo"})
		return
	}
	items, err := h.Service.Repo.ListTransactions(r.Context(), middleware.TenantID(r.Context()), q.Get("batch_id"), q.Get("status"))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, items)
}

func (h TransactionHandler) Create(w http.ResponseWriter, r *http.Request) {
	var req dto.TransactionRequest
	if !Decode(w, r, &req) {
		return
	}
	if !queryIDValido(w, req.BatchID, "batch_id") {
		return
	}
	t, err := h.Service.CreateTransaction(r.Context(), middleware.ActorFrom(r.Context()), &rec.BankTransaction{
		BatchID: req.BatchID, TxnDate: req.TxnDate, Description: req.Description,
		Reference: req.Reference, AmountCents: req.AmountCents, BalanceCents: req.BalanceCents,
	})
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, t)
}

func (h TransactionHandler) Import(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			WriteJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "el archivo CSV o PDF supera el límite de 16 MB"})
			return
		}
		WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "no se pudo leer el archivo CSV o PDF"})
		return
	}
	defer func() { _ = r.MultipartForm.RemoveAll() }()
	batchID := r.FormValue("batch_id")
	if batchID == "" {
		WriteJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "falta el lote (batch_id) para importar"})
		return
	}
	if !queryIDValido(w, batchID, "batch_id") {
		return
	}
	var data []byte
	for _, field := range []string{"file", "files"} {
		fhs := r.MultipartForm.File[field]
		if len(fhs) == 0 {
			continue
		}
		f, err := fhs[0].Open()
		if err != nil {
			WriteError(w, err)
			return
		}
		data, err = io.ReadAll(io.LimitReader(f, (16<<20)+1))
		_ = f.Close()
		if err != nil {
			WriteError(w, err)
			return
		}
		break
	}
	if len(data) > 16<<20 {
		// Nunca importar un estado de cuenta truncado en silencio.
		WriteJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "el archivo CSV o PDF supera el límite de 16 MB"})
		return
	}
	if len(data) == 0 {
		WriteJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "no llegó ningún archivo CSV o PDF"})
		return
	}
	res, err := h.Service.ImportCSV(r.Context(), middleware.ActorFrom(r.Context()), batchID, data)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, res)
}

func (h TransactionHandler) UpdateStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req dto.TransactionStatusRequest
	if !Decode(w, r, &req) {
		return
	}
	if req.Status != "ignorado" && req.Status != "sin_conciliar" {
		WriteError(w, shared.Validation("el estado debe ser ignorado o sin_conciliar"))
		return
	}
	actor := middleware.ActorFrom(r.Context())
	existing, err := h.Service.Repo.GetTransaction(r.Context(), actor.TenantID, id)
	if err != nil {
		WriteError(w, err)
		return
	}
	if existing.Status == "conciliado" && req.Status == "ignorado" {
		WriteError(w, shared.Conflict("ese movimiento ya está conciliado; deshaz la conciliación antes de ignorarlo"))
		return
	}
	if err := h.Service.Repo.UpdateTransactionStatus(r.Context(), actor.TenantID, existing.ID, req.Status); err != nil {
		WriteError(w, err)
		return
	}
	if h.Audit != nil {
		verb := "marcó como ignorado"
		if req.Status == "sin_conciliar" {
			verb = "volvió a dejar por conciliar"
		}
		h.Audit(r.Context(), actor.TenantID, actor.ID, actor.Name, "movimiento_estado",
			fmt.Sprintf("%s %s el movimiento %s por %s.", actor.Name, verb, existing.Description, shared.Cents(existing.AmountCents)))
	}
	updated, err := h.Service.Repo.GetTransaction(r.Context(), actor.TenantID, existing.ID)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, updated)
}
