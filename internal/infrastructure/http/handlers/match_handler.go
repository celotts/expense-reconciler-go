package handlers

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	apprec "expense-reconciler-go/internal/application/reconciliation"
	"expense-reconciler-go/internal/domain/audit"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/infrastructure/http/dto"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
)

type MatchHandler struct {
	Service apprec.MatchingService
	Export  apprec.ExportService
	Audit   audit.Repository
	AuditFn func(ctx context.Context, tenantID, actorID, actorName, action, summary string)
}

func (h MatchHandler) List(w http.ResponseWriter, r *http.Request) {
	if !queryIDValido(w, r.URL.Query().Get("batch_id"), "batch_id") {
		return
	}
	p, paginated, ok := parsePage(w, r, map[string]string{"fecha": "", "monto": ""}, "fecha", "desc")
	if !ok {
		return
	}
	if paginated {
		type pager interface {
			ListMatchesPage(ctx context.Context, tenantID, batchID string, p shared.PageRequest) ([]rec.Match, int64, error)
		}
		repo, isPager := h.Service.Repo.(pager)
		if !isPager {
			WriteError(w, shared.Validation("paginación no disponible"))
			return
		}
		items, total, err := repo.ListMatchesPage(r.Context(), middleware.TenantID(r.Context()), r.URL.Query().Get("batch_id"), p)
		if err != nil {
			WriteError(w, err)
			return
		}
		writePage(w, items, p, total)
		return
	}
	items, err := h.Service.Repo.ListMatches(r.Context(), middleware.TenantID(r.Context()), r.URL.Query().Get("batch_id"))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, items)
}

func (h MatchHandler) Suggestions(w http.ResponseWriter, r *http.Request) {
	batchID := r.URL.Query().Get("batch_id")
	if batchID == "" {
		WriteError(w, shared.Validation("falta el lote (batch_id)"))
		return
	}
	if !queryIDValido(w, batchID, "batch_id") {
		return
	}
	// suggestions are generous: exact amount or within 1 peso, up to 31 days
	items, err := h.Service.Suggestions(r.Context(), middleware.TenantID(r.Context()), batchID, 100, 31)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, items)
}

func (h MatchHandler) Create(w http.ResponseWriter, r *http.Request) {
	var req dto.MatchRequest
	if !Decode(w, r, &req) {
		return
	}
	if len(req.DocumentIDs) == 0 || len(req.DocumentIDs) > 100 || !validIDShape(req.BankTransactionID) {
		WriteError(w, shared.Validation("indica entre 1 y 100 comprobantes y el movimiento bancario a conciliar"))
		return
	}
	for _, docID := range req.DocumentIDs {
		if !validIDShape(docID) {
			WriteError(w, shared.Validation("uno de los comprobantes indicados no tiene un formato válido"))
			return
		}
	}
	for docID, alloc := range req.Allocations {
		if !validIDShape(docID) || alloc <= 0 {
			WriteError(w, shared.Validation("cada monto asignado debe ser mayor a cero y corresponder a un comprobante válido"))
			return
		}
	}
	matches, err := h.Service.ManualAllocated(r.Context(), middleware.ActorFrom(r.Context()), req.DocumentIDs, req.BankTransactionID, req.Allocations)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, matches)
}

func (h MatchHandler) Auto(w http.ResponseWriter, r *http.Request) {
	var req dto.AutoMatchRequest
	if !Decode(w, r, &req) {
		return
	}
	tolCents := int64(0)
	if req.ToleranceCents != nil {
		tolCents = *req.ToleranceCents
	}
	tolDays := 7
	if req.ToleranceDays != nil {
		tolDays = *req.ToleranceDays
	}
	// Tolerancias acotadas: una absurda auto-conciliaría importes que no
	// corresponden. $10,000 y un año ya es más que generoso para un lote.
	if !queryIDValido(w, req.BatchID, "batch_id") {
		return
	}
	if tolCents < 0 || tolCents > 1000000 || tolDays < 0 || tolDays > 366 {
		WriteError(w, shared.Validation("la tolerancia debe estar entre $0 y $10,000 y entre 0 y 366 días"))
		return
	}
	res, err := h.Service.Auto(r.Context(), middleware.ActorFrom(r.Context()), req.BatchID, tolCents, tolDays)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, res)
}

func (h MatchHandler) Delete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := h.Service.Undo(r.Context(), middleware.ActorFrom(r.Context()), id); err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h MatchHandler) ExportFile(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	format := q.Get("format")
	if format == "" {
		format = "csv"
	}
	typ := q.Get("type")
	if typ == "" {
		typ = "reconciliation"
	}
	if format != "csv" && format != "xlsx" {
		WriteError(w, shared.Validation("el formato debe ser csv o xlsx"))
		return
	}
	if !queryIDValido(w, q.Get("batch_id"), "batch_id") {
		return
	}
	if len(typ) > 40 || len(q.Get("bank_account")) > 40 || len(q.Get("iva_account")) > 40 {
		WriteError(w, shared.Validation("los parámetros de exportación son demasiado largos"))
		return
	}
	var name string
	var rows [][]string
	var err error
	if strings.HasPrefix(typ, "poliza-") {
		name, rows, err = h.Export.PolizaRows(r.Context(), middleware.TenantID(r.Context()), q.Get("batch_id"), typ, q.Get("bank_account"), q.Get("iva_account"))
	} else {
		name, rows, err = h.Export.Rows(r.Context(), middleware.TenantID(r.Context()), q.Get("batch_id"), typ)
	}
	if err != nil {
		WriteError(w, err)
		return
	}
	actor := middleware.ActorFrom(r.Context())
	if h.AuditFn != nil {
		h.AuditFn(r.Context(), actor.TenantID, actor.ID, actor.Name, "exportacion",
			fmt.Sprintf("%s exportó %s en formato %s.", actor.Name, name, format))
	}
	switch format {
	case "csv":
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.csv"`, name))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(apprec.RenderCSV(rows))
	case "xlsx":
		data, err := apprec.RenderXLSX(name, rows)
		if err != nil {
			WriteError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.xlsx"`, name))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	default:
		WriteError(w, shared.Validation("el formato debe ser csv o xlsx"))
	}
}

func (h MatchHandler) AuditList(w http.ResponseWriter, r *http.Request) {
	p, paginated, ok := parsePage(w, r, map[string]string{"fecha": "", "accion": "", "actor": ""}, "fecha", "desc")
	if !ok {
		return
	}
	if paginated {
		type pager interface {
			ListPage(ctx context.Context, tenantID string, p shared.PageRequest) ([]audit.Log, int64, error)
		}
		repo, isPager := h.Audit.(pager)
		if !isPager {
			WriteError(w, shared.Validation("paginación no disponible"))
			return
		}
		items, total, err := repo.ListPage(r.Context(), middleware.TenantID(r.Context()), p)
		if err != nil {
			WriteError(w, err)
			return
		}
		writePage(w, items, p, total)
		return
	}
	items, err := h.Audit.List(r.Context(), middleware.TenantID(r.Context()), 200)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, items)
}
