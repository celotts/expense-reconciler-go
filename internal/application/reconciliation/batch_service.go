package reconciliation

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/infrastructure/security"
)

type Actor struct {
	ID, Name, TenantID, Role string
}
type AuditFunc func(ctx context.Context, tenantID, actorID, actorName, action, summary string)

type BatchService struct {
	Repo  rec.Repository
	Audit AuditFunc
}

func (s BatchService) audit(ctx context.Context, a Actor, action, summary string) {
	if s.Audit != nil {
		s.Audit(ctx, a.TenantID, a.ID, a.Name, action, summary)
	}
}

func (s BatchService) Create(ctx context.Context, a Actor, fundingID string, year, month int, expected int64, parentID *string, complementary bool) (*rec.Batch, error) {
	return s.CreateWithBalances(ctx, a, fundingID, year, month, expected, parentID, complementary, nil, nil)
}

// CreateWithBalances: saldo inicial del lote (si nil, el de la fuente) y
// saldo final del estado de cuenta si se captura.
func (s BatchService) CreateWithBalances(ctx context.Context, a Actor, fundingID string, year, month int, expected int64, parentID *string, complementary bool, opening *int64, statement *int64) (*rec.Batch, error) {
	if month < 1 || month > 12 || year < 2000 || year > 2100 {
		return nil, shared.Validation("el periodo del lote no es válido")
	}
	funding, err := s.Repo.GetFunding(ctx, a.TenantID, fundingID)
	if err != nil {
		return nil, err
	}
	for attempt := 0; attempt < 20; attempt++ {
		seq, err := s.Repo.NextFolioSeq(ctx, a.TenantID, year, month)
		if err != nil {
			return nil, err
		}
		b := &rec.Batch{
			ID: security.NewID(), TenantID: a.TenantID, FundingSourceID: fundingID,
			FundingSourceName: funding.Name,
			Folio:             fmt.Sprintf("LOT-%04d-%02d-%03d", year, month, seq+attempt),
			PeriodYear:        year, PeriodMonth: month, Status: "abierto",
			ExpectedTotalCents: expected, ParentBatchID: parentID, IsComplementary: complementary,
			OpeningBalanceCents: openingOr(opening, funding.OpeningBalanceCents), StatementBalanceCents: statement,
			CreatedAt: time.Now(),
		}
		err = s.Repo.CreateBatch(ctx, b)
		if err == nil {
			kind := "creó el lote"
			if complementary {
				kind = "creó el lote complementario"
			}
			s.audit(ctx, a, "lote_creado", fmt.Sprintf("%s %s %s para %s, periodo %04d-%02d.", a.Name, kind, b.Folio, funding.Name, year, month))
			return s.Repo.GetBatch(ctx, a.TenantID, b.ID)
		}
		if !errors.Is(err, shared.ErrConflict) && !strings.Contains(err.Error(), "ya existe") {
			return nil, err
		}
	}
	return nil, shared.Conflict("no se pudo asignar el folio del lote, intenta de nuevo")
}

func (s BatchService) Close(ctx context.Context, a Actor, id, reason string, override bool) (*rec.Batch, error) {
	b, err := s.Repo.GetBatch(ctx, a.TenantID, id)
	if err != nil {
		return nil, err
	}
	if b.Status == "cerrado" {
		return nil, shared.Conflict("ese lote ya está cerrado")
	}
	pd, pt, rd, err := s.Repo.BatchPendingCounts(ctx, a.TenantID, id)
	if err != nil {
		return nil, err
	}
	blockers := rec.CloseBlockers(*b, pd, pt, rd)
	if len(blockers) > 0 && !override {
		return nil, shared.Validation("El lote no se puede cerrar todavía: " + strings.Join(blockers, "; ") + ".")
	}
	if override && strings.TrimSpace(reason) == "" {
		return nil, shared.Validation("para cerrar con diferencia necesitas escribir el motivo")
	}
	if err := s.Repo.UpdateBatchStatus(ctx, a.TenantID, id, "cerrado", strings.TrimSpace(reason)); err != nil {
		return nil, err
	}
	summary := fmt.Sprintf("%s cerró el lote %s. Comprobantes %s, banco %s, diferencia %s.", a.Name, b.Folio,
		shared.Cents(b.DocumentsTotalCents), shared.Cents(b.BankTotalCents), shared.Cents(b.DifferenceCents))
	if override && len(blockers) > 0 {
		summary += " Cierre con autorización pese a: " + strings.Join(blockers, "; ") + ". Motivo: " + strings.TrimSpace(reason)
	} else if strings.TrimSpace(reason) != "" {
		summary += " Motivo: " + strings.TrimSpace(reason)
	}
	if br, err := s.BankReconciliation(ctx, a, id); err == nil {
		summary += " Conciliación bancaria formal: " + br.Explanation
	}
	s.audit(ctx, a, "lote_cerrado", summary)
	return s.Repo.GetBatch(ctx, a.TenantID, id)
}

func (s BatchService) Reopen(ctx context.Context, a Actor, id, reason string) (*rec.Batch, error) {
	b, err := s.Repo.GetBatch(ctx, a.TenantID, id)
	if err != nil {
		return nil, err
	}
	if b.Status != "cerrado" {
		return nil, shared.Conflict("ese lote no está cerrado")
	}
	if strings.TrimSpace(reason) == "" {
		return nil, shared.Validation("escribe el motivo de la reapertura")
	}
	if err := s.Repo.UpdateBatchStatus(ctx, a.TenantID, id, "abierto", ""); err != nil {
		return nil, err
	}
	s.audit(ctx, a, "lote_reabierto", fmt.Sprintf("%s reabrió el lote %s. Motivo: %s", a.Name, b.Folio, strings.TrimSpace(reason)))
	return s.Repo.GetBatch(ctx, a.TenantID, id)
}

func (s BatchService) Complementary(ctx context.Context, a Actor, id string) (*rec.Batch, error) {
	parent, err := s.Repo.GetBatch(ctx, a.TenantID, id)
	if err != nil {
		return nil, err
	}
	return s.Create(ctx, a, parent.FundingSourceID, parent.PeriodYear, parent.PeriodMonth, 0, &parent.ID, true)
}

func openingOr(v *int64, def int64) int64 {
	if v != nil {
		return *v
	}
	return def
}
