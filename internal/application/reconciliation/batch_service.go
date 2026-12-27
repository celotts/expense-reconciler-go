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
	if err := ensureAccountingPeriodOpen(ctx, s.Repo, a.TenantID, year, month); err != nil {
		return nil, err
	}
	// Saldo inicial arrastrado: si el mes anterior cerró, el inicial de
	// este lote es el final de esa fuente, no el saldo estático de la
	// fuente. Solo se respeta un inicial capturado a mano si no hay cierre.
	if opening == nil {
		opening = carriedOpeningCents(ctx, s.Repo, a.TenantID, fundingID, year, month)
	}
	if !complementary {
		batches, err := s.Repo.ListBatches(ctx, a.TenantID)
		if err != nil {
			return nil, err
		}
		for _, existing := range batches {
			if existing.FundingSourceID == fundingID && existing.PeriodYear == year &&
				existing.PeriodMonth == month && existing.Status == "cerrado" {
				return nil, shared.Conflict(fmt.Sprintf("ya hay un lote cerrado de %s para el periodo %04d-%02d (%s); no se crea otro lote normal de ese periodo, usa un lote complementario o reabre el cerrado con un motivo", funding.Name, year, month, existing.Folio))
			}
		}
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
	if err := ensureAccountingPeriodOpen(ctx, s.Repo, a.TenantID, b.PeriodYear, b.PeriodMonth); err != nil {
		return nil, err
	}
	pd, pt, rd, err := s.Repo.BatchPendingCounts(ctx, a.TenantID, id)
	if err != nil {
		return nil, err
	}
	// Aprobación pendiente (incluida la extemporánea) NO se salta con
	// override: el override solo cubre diferencia/pendientes de
	// conciliación con motivo, nunca una aprobación que falta.
	docs, err := s.Repo.ListDocuments(ctx, a.TenantID, id, "", "")
	if err != nil {
		return nil, err
	}
	approvalPending, extempPending := 0, 0
	for _, d := range docs {
		if d.Status == "duplicado" || d.ApprovalStatus != "pendiente" {
			continue
		}
		approvalPending++
		if d.Extemporaneous || rec.IsExtemporaneous(d, b) {
			extempPending++
		}
	}
	if approvalPending > 0 {
		return nil, shared.Validation(fmt.Sprintf("El lote no se puede cerrar todavía: hay %d comprobante(s) con aprobación pendiente (%d extemporáneo(s)); la aprobación pendiente no se salta con el cierre con autorización, primero aprueba o rechaza cada comprobante.", approvalPending, extempPending))
	}
	blockers := rec.CloseBlockers(*b, pd, pt, rd)
	if len(blockers) > 0 && !override {
		return nil, shared.Validation("El lote no se puede cerrar todavía: " + strings.Join(blockers, "; ") + ".")
	}
	if override && strings.TrimSpace(reason) == "" {
		return nil, shared.Validation("para cerrar con diferencia necesitas escribir el motivo")
	}
	// Cierre fail-closed con el repo real: recuento dentro de la tx con
	// periodo/lote bloqueados. La foto de arriba solo da el error
	// temprano; la que manda es la del recuento. Los fakes sin el
	// método caen al update condicional de siempre.
	type batchCloserTx interface {
		CloseBatchTx(ctx context.Context, tenantID, id, reason string, recount rec.BatchCloseRecount) (*rec.Batch, error)
	}
	if repo, ok := s.Repo.(batchCloserTx); ok {
		var recountBlockers []string
		closed, err := repo.CloseBatchTx(ctx, a.TenantID, id, strings.TrimSpace(reason),
			func(fresh *rec.Batch, pd, pt, rd, approvalPending, extempPending int) error {
				if approvalPending > 0 {
					return shared.Validation(fmt.Sprintf("El lote no se puede cerrar todavía: hay %d comprobante(s) con aprobación pendiente (%d extemporáneo(s)); la aprobación pendiente no se salta con el cierre con autorización, primero aprueba o rechaza cada comprobante.", approvalPending, extempPending))
				}
				recountBlockers = rec.CloseBlockers(*fresh, pd, pt, rd)
				if len(recountBlockers) > 0 && !override {
					return shared.Validation("El lote no se puede cerrar todavía: " + strings.Join(recountBlockers, "; ") + ".")
				}
				if override && strings.TrimSpace(reason) == "" {
					return shared.Validation("para cerrar con diferencia necesitas escribir el motivo")
				}
				return nil
			})
		if err != nil {
			return nil, err
		}
		b, blockers = closed, recountBlockers
	} else if err := s.Repo.UpdateBatchStatus(ctx, a.TenantID, id, "cerrado", strings.TrimSpace(reason)); err != nil {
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
	if err := ensureAccountingPeriodOpen(ctx, s.Repo, a.TenantID, b.PeriodYear, b.PeriodMonth); err != nil {
		return nil, err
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
