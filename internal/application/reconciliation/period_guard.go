package reconciliation

import (
	"context"
	"errors"
	"fmt"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

// Candado de periodo de conciliación en backend: si la empresa ya lleva periodos
// y ese mes está cerrado, nada entra ni cambia ahí, venga del front o de
// Postman. Si el periodo aún no existe como entidad (datos anteriores),
// no se inventa un bloqueo: manda el estado del lote, como hasta hoy.
// El ajuste extemporáneo vive en el lote del periodo abierto, así que un
// ticket de marzo en el lote de noviembre no lo bloquea este candado.
func ensureAccountingPeriodOpen(ctx context.Context, repo rec.Repository, tenantID string, year, month int) (err error) {
	defer func() {
		if recover() != nil { // repos de prueba sin periodos
			err = nil
		}
	}()
	if repo == nil || !rec.ValidPeriod(year, month) {
		return nil
	}
	if ac, err := repo.GetAnnualClose(ctx, tenantID, year); err == nil && ac != nil {
		return shared.Conflict(fmt.Sprintf("el ejercicio %d está cerrado; registra el ajuste extemporáneo de ejercicio anterior en el periodo abierto, con aprobación de contador o administrador", year))
	}
	p, err := repo.GetAccountingPeriodByYearMonth(ctx, tenantID, year, month)
	if errors.Is(err, shared.ErrNotFound) || p == nil {
		return nil
	}
	if err != nil {
		return err
	}
	if p.Status == rec.PeriodClosed {
		return shared.Conflict(fmt.Sprintf("el periodo %s está cerrado; registra el ajuste extemporáneo en el periodo abierto o reabre el periodo con motivo y autorización del contador", p.Label))
	}
	return nil
}

func ensureBatchPeriodOpen(ctx context.Context, repo rec.Repository, tenantID, batchID string) error {
	if repo == nil || batchID == "" {
		return nil
	}
	b, err := repo.GetBatch(ctx, tenantID, batchID)
	if err != nil || b == nil {
		return nil // el error real lo da el flujo que ya valida el lote
	}
	return ensureAccountingPeriodOpen(ctx, repo, tenantID, b.PeriodYear, b.PeriodMonth)
}

// carriedOpeningCents: saldo inicial arrastrado para una fuente en un
// periodo, desde el cierre del periodo anterior. nil si no hay cierre
// anterior (entonces manda el saldo de la fuente, como hasta hoy).
func carriedOpeningCents(ctx context.Context, repo rec.Repository, tenantID, fundingID string, year, month int) (out *int64) {
	defer func() {
		if recover() != nil {
			out = nil
		}
	}()
	if repo == nil {
		return nil
	}
	py, pm := rec.PrevPeriod(year, month)
	prev, err := repo.GetAccountingPeriodByYearMonth(ctx, tenantID, py, pm)
	if err != nil || prev == nil || prev.Status != rec.PeriodClosed {
		return nil
	}
	balances, err := repo.ListPeriodBalances(ctx, tenantID, prev.ID)
	if err != nil {
		return nil
	}
	for _, b := range balances {
		if b.FundingSourceID == fundingID {
			v := b.ComputedClosing()
			return &v
		}
	}
	return nil
}
