package handlers

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/infrastructure/http/dto"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
	"expense-reconciler-go/internal/infrastructure/security"
)

type FundingHandler struct {
	Repo  rec.Repository
	Audit func(ctx context.Context, tenantID, actorID, actorName, action, summary string)
}

func fundingFrom(req dto.FundingRequest, tenantID, id string) (*rec.FundingSource, error) {
	if strings.TrimSpace(req.Name) == "" {
		return nil, shared.Validation("el nombre de la fuente es obligatorio")
	}
	if req.Type == "" {
		req.Type = "banco"
	}
	if !rec.ValidFundingType(req.Type) {
		return nil, shared.Validation("el tipo debe ser banco, caja_chica, tarjeta, efectivo_empleado o anticipo")
	}
	if req.Last4 != "" && (len(req.Last4) != 4 || strings.Trim(req.Last4, "0123456789") != "") {
		return nil, shared.Validation("los últimos 4 dígitos deben ser exactamente 4 números")
	}
	if req.OpeningBalanceCents < 0 || req.FixedFundCents < 0 || req.CreditLimitCents < 0 {
		return nil, shared.Validation("saldo inicial, fondo fijo y límite no pueden ser negativos")
	}
	if (req.Type == "anticipo" || req.Type == "efectivo_empleado") && strings.TrimSpace(req.ResponsibleName) == "" {
		return nil, shared.Validation("escribe el responsable: el anticipo o efectivo es de una persona")
	}
	if len(req.Name) > 200 || len(req.Bank) > 100 || len(req.ResponsibleName) > 200 {
		return nil, shared.Validation("el nombre o el banco es demasiado largo")
	}
	cur := strings.ToUpper(strings.TrimSpace(req.Currency))
	if cur == "" {
		cur = "MXN"
	}
	if len(cur) != 3 || strings.Trim(cur, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
		return nil, shared.Validation("la moneda debe ser un código de 3 letras, por ejemplo MXN")
	}
	active := true
	if req.Active != nil {
		active = *req.Active
	}
	return &rec.FundingSource{
		ID: id, TenantID: tenantID, Name: strings.TrimSpace(req.Name), Type: req.Type,
		Bank: req.Bank, Last4: req.Last4, Currency: cur,
		OpeningBalanceCents: req.OpeningBalanceCents, FixedFundCents: req.FixedFundCents, CreditLimitCents: req.CreditLimitCents, ResponsibleName: strings.TrimSpace(req.ResponsibleName), Active: active,
	}, nil
}

func (h FundingHandler) List(w http.ResponseWriter, r *http.Request) {
	p, paginated, ok := parsePage(w, r, map[string]string{"nombre": "", "tipo": "", "fecha": ""}, "nombre", "asc")
	if !ok {
		return
	}
	if paginated {
		type pager interface {
			ListFundingPage(ctx context.Context, tenantID string, p shared.PageRequest) ([]rec.FundingSource, int64, error)
		}
		repo, isPager := h.Repo.(pager)
		if !isPager {
			WriteError(w, shared.Validation("paginación no disponible"))
			return
		}
		items, total, err := repo.ListFundingPage(r.Context(), middleware.TenantID(r.Context()), p)
		if err != nil {
			WriteError(w, err)
			return
		}
		writePage(w, items, p, total)
		return
	}
	items, err := h.Repo.ListFunding(r.Context(), middleware.TenantID(r.Context()))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, items)
}

func (h FundingHandler) Create(w http.ResponseWriter, r *http.Request) {
	var req dto.FundingRequest
	if !Decode(w, r, &req) {
		return
	}
	actor := middleware.ActorFrom(r.Context())
	f, err := fundingFrom(req, actor.TenantID, security.NewID())
	if err != nil {
		WriteError(w, err)
		return
	}
	if err := h.Repo.CreateFunding(r.Context(), f); err != nil {
		WriteError(w, err)
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), actor.TenantID, actor.ID, actor.Name, "fuente_creada",
			fmt.Sprintf("%s creó la fuente de fondos %s (%s).", actor.Name, f.Name, f.Type))
	}
	created, err := h.Repo.GetFunding(r.Context(), actor.TenantID, f.ID)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, created)
}

func (h FundingHandler) Update(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req dto.FundingRequest
	if !Decode(w, r, &req) {
		return
	}
	actor := middleware.ActorFrom(r.Context())
	// Primero que exista en mi empresa: una fuente de otra empresa es 404
	// y no se actualiza ni se audita como si hubiera pasado.
	if _, err := h.Repo.GetFunding(r.Context(), actor.TenantID, id); err != nil {
		WriteError(w, err)
		return
	}
	f, err := fundingFrom(req, actor.TenantID, id)
	if err != nil {
		WriteError(w, err)
		return
	}
	if err := h.Repo.UpdateFunding(r.Context(), f); err != nil {
		WriteError(w, err)
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), actor.TenantID, actor.ID, actor.Name, "fuente_actualizada",
			fmt.Sprintf("%s actualizó la fuente de fondos %s.", actor.Name, f.Name))
	}
	updated, err := h.Repo.GetFunding(r.Context(), actor.TenantID, f.ID)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, updated)
}

// Dashboard lives here as it aggregates funding balances.
func (h FundingHandler) Dashboard(w http.ResponseWriter, r *http.Request) {
	d, err := h.Repo.Dashboard(r.Context(), middleware.TenantID(r.Context()))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, d)
}
