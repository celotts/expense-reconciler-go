package handlers

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	apprec "expense-reconciler-go/internal/application/reconciliation"
	"expense-reconciler-go/internal/domain/audit"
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
	matches, err := h.Service.Manual(r.Context(), middleware.ActorFrom(r.Context()), req.DocumentIDs, req.BankTransactionID)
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
	res, err := h.Service.Auto(r.Context(), middleware.ActorFrom(r.Context()), req.BatchID, tolCents, tolDays)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, res)
}

func (h MatchHandler) Delete(w http.ResponseWriter, r *http.Request) {
	if err := h.Service.Undo(r.Context(), middleware.ActorFrom(r.Context()), r.PathValue("id")); err != nil {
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
	if format != "csv" && format != "xlsx" {
		WriteError(w, shared.Validation("el formato debe ser csv o xlsx"))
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
	items, err := h.Audit.List(r.Context(), middleware.TenantID(r.Context()), 200)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, items)
}
