package reconciliation

import (
	"context"
	"errors"
	"fmt"
	"strings"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/infrastructure/security"
)

// Reverso: cómo se corrige un error sin romper saldos.
//   - Mismo mes abierto y sin aprobar/conciliar: se corrige la captura.
//   - Ya aprobado/conciliado, mes cerrado o ejercicio cerrado: reverso
//     trazable en el periodo abierto donde se detecta. El original y el mes
//     cerrado no se tocan; el efecto entra en ajustes de ese periodo y se
//     arrastra corregido al siguiente. IVA ya acreditado se revierte en el
//     periodo abierto y el contador evalúa complementaria si ya declaró.
//
// CreateReversal: el IVA del reverso lo deriva el servidor del IVA
// acreditable guardado (proporcional al importe reversado); el parámetro
// ivaCents del cliente se ignora para que nadie imponga un acreditable.
func (s PeriodService) CreateReversal(ctx context.Context, a Actor, documentID string, targetYear, targetMonth int, amountCents, _ int64, reason, originalAdjustmentID string) (*rec.PeriodAdjustment, error) {
	if err := requireContador(a, "crear un reverso"); err != nil {
		return nil, err
	}
	if strings.TrimSpace(reason) == "" {
		return nil, shared.Validation("escribe el motivo del reverso: qué error se corrige y cómo se detectó")
	}
	if !rec.ValidPeriod(targetYear, targetMonth) {
		return nil, shared.Validation("indica el periodo abierto donde se registra el reverso (año y mes)")
	}
	if err := ensureAccountingPeriodOpen(ctx, s.Repo, a.TenantID, targetYear, targetMonth); err != nil {
		return nil, err
	}
	d, err := s.Repo.GetDocument(ctx, a.TenantID, documentID)
	if err != nil {
		return nil, err
	}
	batch, err := s.Repo.GetBatch(ctx, a.TenantID, d.BatchID)
	if err != nil {
		return nil, err
	}
	kind := rec.AdjustmentReversal
	limit := d.TotalCents
	if originalAdjustmentID != "" {
		orig, err := s.Repo.GetPeriodAdjustment(ctx, a.TenantID, originalAdjustmentID)
		if err != nil {
			return nil, err
		}
		if orig.DocumentID != documentID || orig.Status != rec.AdjustmentApproved {
			return nil, shared.Validation("solo se revierte un reverso aprobado de este mismo comprobante")
		}
		kind = rec.AdjustmentReversalOfReversal
		limit = orig.AmountCents
	}
	if d.Status == "duplicado" && kind == rec.AdjustmentReversal {
		return nil, shared.Validation("ese comprobante ya está marcado duplicado y fuera de totales; no necesita reverso")
	}
	if amountCents < 0 {
		return nil, shared.Validation("el importe del reverso no puede ser negativo; déjalo en cero para revertir el total")
	}
	if amountCents == 0 {
		amountCents = limit // reverso total por defecto
	}
	if amountCents > limit {
		return nil, shared.Validation(fmt.Sprintf("el reverso %s excede el importe a corregir %s", shared.Cents(amountCents), shared.Cents(limit)))
	}
	already, err := s.Repo.ApprovedReversalCents(ctx, a.TenantID, documentID, originalAdjustmentID)
	if err != nil {
		return nil, err
	}
	if already+amountCents > limit {
		return nil, shared.Validation(fmt.Sprintf("ya hay reversos por %s; este excedería el importe original %s", shared.Cents(already), shared.Cents(limit)))
	}
	// IVA derivado, nunca del cliente: proporcional al IVA acreditable
	// del comprobante (o del reverso original), redondeado al centavo.
	ivaBase, ivaTotal := d.CreditableIVACents, d.TotalCents
	if kind == rec.AdjustmentReversalOfReversal {
		orig, err := s.Repo.GetPeriodAdjustment(ctx, a.TenantID, originalAdjustmentID)
		if err != nil {
			return nil, err
		}
		ivaBase, ivaTotal = orig.IVACents, orig.AmountCents
	}
	ivaCents := proportionalCents(ivaBase, amountCents, ivaTotal)
	if ivaCents > amountCents {
		ivaCents = amountCents
	}
	originYear, originMonth := batch.PeriodYear, batch.PeriodMonth
	if d.AccountingPeriodYear > 0 {
		originYear, originMonth = d.AccountingPeriodYear, d.AccountingPeriodMonth
	}
	if targetYear*12+targetMonth < originYear*12+originMonth {
		return nil, shared.Validation("el reverso se registra en el periodo abierto donde se detecta el error, no en un periodo anterior al documento")
	}
	effect := fmt.Sprintf("Resta %s del gasto en %s (ajuste separado); el mes de origen %s no se modifica y el saldo corregido se arrastra al siguiente. Si el IVA ya se acreditó o el periodo ya se declaró, el contador evalúa declaración complementaria.",
		shared.Cents(amountCents), rec.PeriodLabel(targetYear, targetMonth), rec.PeriodLabel(originYear, originMonth))
	if kind == rec.AdjustmentReversalOfReversal {
		effect = fmt.Sprintf("Vuelve a sumar %s en %s porque el reverso anterior fue un error; todo queda trazado y el saldo se arrastra corregido.",
			shared.Cents(amountCents), rec.PeriodLabel(targetYear, targetMonth))
	}
	adj := &rec.PeriodAdjustment{
		ID: security.NewID(), TenantID: a.TenantID, DocumentID: documentID,
		OriginalAdjustmentID: originalAdjustmentID, Kind: kind, Status: rec.AdjustmentPending,
		OriginYear: originYear, OriginMonth: originMonth, TargetYear: targetYear, TargetMonth: targetMonth,
		AmountCents: amountCents, IVACents: ivaCents, Reason: strings.TrimSpace(reason), Effect: effect,
		CreatedBy: a.ID, CreatedByName: a.Name,
	}
	if err := s.Repo.CreatePeriodAdjustment(ctx, adj); err != nil {
		return nil, err
	}
	s.audit(ctx, a, "reverso_creado", fmt.Sprintf("%s creó un %s pendiente por %s del comprobante de %s, a registrar en %s. Motivo: %s",
		a.Name, kind, shared.Cents(amountCents), rec.PeriodLabel(originYear, originMonth), rec.PeriodLabel(targetYear, targetMonth), adj.Reason))
	return s.Repo.GetPeriodAdjustment(ctx, a.TenantID, adj.ID)
}

func (s PeriodService) DecideReversal(ctx context.Context, a Actor, id string, approve bool, reason string) (*rec.PeriodAdjustment, error) {
	if err := requireAdminDecision(a, "aprobar o rechazar un reverso"); err != nil {
		return nil, err
	}
	if strings.TrimSpace(reason) == "" {
		return nil, shared.Validation("escribe el motivo de la decisión del reverso")
	}
	adj, err := s.Repo.GetPeriodAdjustment(ctx, a.TenantID, id)
	if err != nil {
		return nil, err
	}
	if adj.Status != rec.AdjustmentPending {
		return nil, shared.Conflict("ese reverso ya fue decidido")
	}
	if adj.CreatedBy != "" && adj.CreatedBy == a.ID {
		return nil, shared.Validation("no puedes aprobar tu propio reverso; lo aprueba otro administrador")
	}
	if err := ensureAccountingPeriodOpen(ctx, s.Repo, a.TenantID, adj.TargetYear, adj.TargetMonth); err != nil {
		return nil, err
	}
	if approve {
		// Revalidar contra el estado de ahora: el comprobante sigue
		// existiendo, no es duplicado y los reversos (pendientes +
		// aprobados) no exceden el importe a corregir, aunque dos
		// solicitudes se hayan creado a la vez.
		d, err := s.Repo.GetDocument(ctx, a.TenantID, adj.DocumentID)
		if err != nil {
			return nil, err
		}
		limit := d.TotalCents
		if adj.OriginalAdjustmentID != "" {
			orig, err := s.Repo.GetPeriodAdjustment(ctx, a.TenantID, adj.OriginalAdjustmentID)
			if err != nil {
				return nil, err
			}
			limit = orig.AmountCents
		} else if d.Status == "duplicado" {
			return nil, shared.Validation("ese comprobante ya está marcado duplicado y fuera de totales; el reverso ya no aplica, recházalo con motivo")
		}
		total, err := s.Repo.ApprovedReversalCents(ctx, a.TenantID, adj.DocumentID, adj.OriginalAdjustmentID)
		if err != nil {
			return nil, err
		}
		if total > limit {
			return nil, shared.Conflict(fmt.Sprintf("los reversos de ese comprobante ya suman %s y exceden el importe a corregir %s; no se aprueba otro hasta resolver el exceso", shared.Cents(total), shared.Cents(limit)))
		}
	}
	status := rec.AdjustmentRejected
	if approve {
		status = rec.AdjustmentApproved
	}
	if err := s.Repo.UpdatePeriodAdjustmentApproval(ctx, a.TenantID, id, status, a.ID, a.Name, strings.TrimSpace(reason)); err != nil {
		return nil, err
	}
	s.audit(ctx, a, "reverso_"+status, fmt.Sprintf("%s %s el reverso por %s a registrar en %s. Motivo: %s. %s",
		a.Name, status, shared.Cents(adj.AmountCents), rec.PeriodLabel(adj.TargetYear, adj.TargetMonth), strings.TrimSpace(reason), adj.Effect))
	return s.Repo.GetPeriodAdjustment(ctx, a.TenantID, id)
}

func (s PeriodService) ListAdjustments(ctx context.Context, a Actor, targetYear, targetMonth int) ([]rec.PeriodAdjustment, error) {
	return s.Repo.ListPeriodAdjustments(ctx, a.TenantID, targetYear, targetMonth)
}

// AnnualClose: cierre del ejercicio. Exige diciembre cerrado y ningún
// periodo del año abierto; abre enero siguiente con saldos de balance
// (banco, caja, proveedores, IVA, tránsito) y gasto acumulado en cero.
// Alcance real: no traslada utilidad a capital porque el producto no es
// contabilidad general; reporta gasto acumulado del ejercicio cerrado.
func (s PeriodService) AnnualClose(ctx context.Context, a Actor, year int, reason string) (*rec.AnnualClose, error) {
	if err := requireContador(a, "cerrar el ejercicio anual de conciliación"); err != nil {
		return nil, err
	}
	if year < 2000 || year > 2100 {
		return nil, shared.Validation("indica el ejercicio (año) a cerrar")
	}
	if existing, err := s.Repo.GetAnnualClose(ctx, a.TenantID, year); err == nil && existing != nil {
		return nil, shared.Conflict(fmt.Sprintf("el ejercicio %d ya está cerrado", year))
	} else if err != nil && !errors.Is(err, shared.ErrNotFound) {
		return nil, err
	}
	periods, err := s.Repo.ListAccountingPeriods(ctx, a.TenantID)
	if err != nil {
		return nil, err
	}
	var dec *rec.AccountingPeriod
	for i := range periods {
		p := periods[i]
		if p.PeriodYear == year && p.Status != rec.PeriodClosed {
			return nil, shared.Validation(fmt.Sprintf("no se cierra el ejercicio %d con %s sin cerrar; cierra los meses en orden primero", year, p.Label))
		}
		if p.PeriodYear == year && p.PeriodMonth == 12 {
			cp := p
			dec = &cp
		}
	}
	if dec == nil {
		return nil, shared.Validation(fmt.Sprintf("no existe el periodo de diciembre %d cerrado; primero cierra diciembre y luego el ejercicio", year))
	}
	ac := &rec.AnnualClose{ID: security.NewID(), TenantID: a.TenantID, Year: year, Status: rec.PeriodClosed,
		Reason: strings.TrimSpace(reason), ClosedBy: a.ID, ClosedByName: a.Name}
	if err := s.Repo.CreateAnnualClose(ctx, ac); err != nil {
		return nil, err
	}
	// Enero siguiente: ya lo abrió el cierre de diciembre; si no, se crea.
	jan, err := s.Repo.GetAccountingPeriodByYearMonth(ctx, a.TenantID, year+1, 1)
	if errors.Is(err, shared.ErrNotFound) || jan == nil {
		jan = &rec.AccountingPeriod{ID: security.NewID(), TenantID: a.TenantID, PeriodYear: year + 1, PeriodMonth: 1,
			Status: rec.PeriodOpen, OpenedBy: a.ID}
		if err := s.Repo.CreateAccountingPeriod(ctx, jan); err != nil {
			return nil, err
		}
		jan, err = s.Repo.GetAccountingPeriod(ctx, a.TenantID, jan.ID)
		if err != nil {
			return nil, err
		}
	}
	decBalances, _ := s.Repo.ListPeriodBalances(ctx, a.TenantID, dec.ID)
	opening := rec.OpeningFromPrevious(decBalances, year+1, 1)
	s.audit(ctx, a, "cierre_anual", fmt.Sprintf("%s cerró el ejercicio %d. Enero %d abre con saldos de balance arrastrados y gasto acumulado en cero; un documento del año cerrado entra como ajuste extemporáneo de ejercicio anterior con aprobación del administrador. Motivo: %s",
		a.Name, year, year+1, strings.TrimSpace(reason)))
	out, err := s.Repo.GetAnnualClose(ctx, a.TenantID, year)
	if err != nil {
		return nil, err
	}
	out.NextPeriod = jan
	out.Balances = opening
	out.Explanation = fmt.Sprintf("Ejercicio %d cerrado. Se arrastran banco, caja, proveedores, IVA y tránsito; el gasto acumulado del ejercicio se reinicia en enero %d. Este producto controla conciliación de gastos, no sustituye contabilidad general ni determinación fiscal.", year, year+1)
	return out, nil
}

// proportionalCents reparte base en la proporción amount/total con
// redondeo al centavo más cercano, sin flotantes.
func proportionalCents(base, amount, total int64) int64 {
	if base <= 0 || amount <= 0 || total <= 0 {
		return 0
	}
	if amount >= total {
		return base
	}
	return (base*amount + total/2) / total
}
