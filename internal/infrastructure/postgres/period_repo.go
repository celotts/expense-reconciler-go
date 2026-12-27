package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/infrastructure/security"
)

// querier: Pool o Tx indistintamente, para recalcular stats/saldos
// DENTRO de la transacción de cierre (misma foto que se guarda).
type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

const periodCols = `id,tenant_id,period_year,period_month,status,close_reason,close_version,reopen_count,
COALESCE(opened_by::text,''),COALESCE(closed_by::text,''),COALESCE(reopened_by::text,''),
opened_at,closed_at,reopened_at,created_at`

func scanPeriod(row pgx.Row) (*rec.AccountingPeriod, error) {
	var p rec.AccountingPeriod
	err := row.Scan(&p.ID, &p.TenantID, &p.PeriodYear, &p.PeriodMonth, &p.Status, &p.CloseReason,
		&p.CloseVersion, &p.ReopenCount, &p.OpenedBy, &p.ClosedBy, &p.ReopenedBy,
		&p.OpenedAt, &p.ClosedAt, &p.ReopenedAt, &p.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, shared.ErrNotFound
	}
	if err != nil {
		return nil, mapErr(err)
	}
	p.Period = rec.PeriodCode(p.PeriodYear, p.PeriodMonth)
	p.Label = rec.PeriodLabel(p.PeriodYear, p.PeriodMonth)
	return &p, nil
}

func (r ReconciliationRepo) CreateAccountingPeriod(ctx context.Context, p *rec.AccountingPeriod) error {
	_, err := r.Pool.Exec(ctx, `INSERT INTO accounting_periods(id,tenant_id,period_year,period_month,status,opened_by)
		VALUES($1,$2,$3,$4,$5,$6)`, p.ID, p.TenantID, p.PeriodYear, p.PeriodMonth, p.Status, uuidArg(p.OpenedBy))
	return mapErr(err)
}

func (r ReconciliationRepo) ListAccountingPeriods(ctx context.Context, tenantID string) ([]rec.AccountingPeriod, error) {
	rows, err := r.Pool.Query(ctx, `SELECT `+periodCols+` FROM accounting_periods WHERE tenant_id=$1 ORDER BY period_year, period_month`, tenantID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []rec.AccountingPeriod{}
	for rows.Next() {
		p, err := scanPeriod(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

func (r ReconciliationRepo) GetAccountingPeriod(ctx context.Context, tenantID, id string) (*rec.AccountingPeriod, error) {
	return scanPeriod(r.Pool.QueryRow(ctx, `SELECT `+periodCols+` FROM accounting_periods WHERE tenant_id=$1 AND id=$2`, tenantID, id))
}

func (r ReconciliationRepo) GetAccountingPeriodByYearMonth(ctx context.Context, tenantID string, year, month int) (*rec.AccountingPeriod, error) {
	return scanPeriod(r.Pool.QueryRow(ctx, `SELECT `+periodCols+` FROM accounting_periods WHERE tenant_id=$1 AND period_year=$2 AND period_month=$3`, tenantID, year, month))
}

// UpdateAccountingPeriodStatus: solo transiciones que NO resucitan un
// periodo cerrado. Pasar a revisión exige abierto/en_revision en el
// propio UPDATE (condicional): si el cierre confirmó en medio, 0 filas
// y conflicto en español, nunca vuelve a en_revision en silencio. La
// reapertura de un cerrado va por ReopenAccountingPeriodTx, que además
// revisa el siguiente en la misma transacción.
func (r ReconciliationRepo) UpdateAccountingPeriodStatus(ctx context.Context, tenantID, id, status, reason, actorID string) error {
	var q string
	switch status {
	case rec.PeriodInReview:
		q = `UPDATE accounting_periods SET status='en_revision',
			close_reason=CASE WHEN $3<>'' THEN $3 ELSE close_reason END
			WHERE tenant_id=$1 AND id=$2 AND status IN ('abierto','en_revision')`
	case rec.PeriodOpen:
		q = `UPDATE accounting_periods SET status='abierto' WHERE tenant_id=$1 AND id=$2 AND status<>'cerrado'`
	default:
		return shared.Validation("estado de periodo no válido")
	}
	ct, err := r.Pool.Exec(ctx, q, tenantID, id, reason, uuidArg(actorID))
	if err != nil {
		return mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		if _, gerr := r.GetAccountingPeriod(ctx, tenantID, id); gerr == nil {
			return shared.Conflict("ese periodo ya está cerrado; no se mueve a revisión ni se reabre sin el flujo de reapertura con motivo")
		}
		return shared.ErrNotFound
	}
	return nil
}

// ReviewAccountingPeriod: abierto/en_revision -> en_revision condicional.
func (r ReconciliationRepo) ReviewAccountingPeriod(ctx context.Context, tenantID, id, actorID string) error {
	return r.UpdateAccountingPeriodStatus(ctx, tenantID, id, rec.PeriodInReview, "", actorID)
}

// ReopenAccountingPeriodTx reabre solo si sigue cerrado y el siguiente
// no cerró, revisado con ambas filas bloqueadas en la misma tx (orden
// cronológico: este periodo y luego el siguiente, igual que el cierre).
// Si el siguiente cerró en medio, conflicto y no se reabre nada.
func (r ReconciliationRepo) ReopenAccountingPeriodTx(ctx context.Context, tenantID, periodID, actorID, reason string) error {
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return mapErr(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout='15s'`); err != nil {
		return mapErr(err)
	}
	var status string
	var year, month int
	err = tx.QueryRow(ctx, `SELECT status,period_year,period_month FROM accounting_periods WHERE tenant_id=$1 AND id=$2 FOR UPDATE`, tenantID, periodID).Scan(&status, &year, &month)
	if errors.Is(err, pgx.ErrNoRows) {
		return shared.ErrNotFound
	}
	if err != nil {
		return mapErr(err)
	}
	if status != rec.PeriodClosed {
		return shared.Conflict("ese periodo no está cerrado")
	}
	ny, nm := rec.NextPeriod(year, month)
	var nextStatus string
	err = tx.QueryRow(ctx, `SELECT status FROM accounting_periods WHERE tenant_id=$1 AND period_year=$2 AND period_month=$3 FOR UPDATE`, tenantID, ny, nm).Scan(&nextStatus)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return mapErr(err)
	}
	if nextStatus == rec.PeriodClosed {
		return shared.Conflict("no se reabre " + rec.PeriodLabel(year, month) + " porque " + rec.PeriodLabel(ny, nm) + " ya está cerrado; reabre primero el siguiente, en orden inverso, o registra el ajuste en el periodo abierto")
	}
	ct, err := tx.Exec(ctx, `UPDATE accounting_periods SET status='en_revision',
		reopen_count=reopen_count+1, reopened_by=$4::uuid, reopened_at=now(),
		close_reason=CASE WHEN $3<>'' THEN $3 ELSE close_reason END
		WHERE tenant_id=$1 AND id=$2 AND status='cerrado'`, tenantID, periodID, reason, uuidArg(actorID))
	if err != nil {
		return mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return shared.Conflict("ese periodo cambió mientras lo reabrías; recarga y revisa su estado actual")
	}
	return mapErr(tx.Commit(ctx))
}

// PeriodStats agrega todos los lotes de la empresa en el periodo, cualquier
// fuente. Duplicados fuera de totales; extemporáneo aprobado separado.
func (r ReconciliationRepo) PeriodStats(ctx context.Context, tenantID string, year, month int) (*rec.PeriodStats, error) {
	return periodStats(ctx, r.Pool, tenantID, year, month)
}

func periodStats(ctx context.Context, q querier, tenantID string, year, month int) (*rec.PeriodStats, error) {
	var s rec.PeriodStats
	err := q.QueryRow(ctx, `
SELECT
 (SELECT count(*) FROM batches WHERE tenant_id=$1 AND period_year=$2 AND period_month=$3),
 (SELECT count(*) FROM batches WHERE tenant_id=$1 AND period_year=$2 AND period_month=$3 AND status<>'cerrado'),
 (SELECT count(*) FROM batches WHERE tenant_id=$1 AND period_year=$2 AND period_month=$3 AND status='cerrado'),
 (SELECT count(*) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3),
 (SELECT count(*) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND d.status<>'duplicado' AND d.approval_status='pendiente'),
 (SELECT count(*) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND d.status<>'duplicado' AND d.extemporaneous AND d.approval_status='pendiente'),
 (SELECT count(*) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND d.extemporaneous AND d.approval_status='aprobado' AND d.status IN ('validado','conciliado') AND d.cfdi_status<>'cancelado' AND d.cfdi_type IN ('','I')),
 COALESCE((SELECT sum(d.total_cents) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND d.extemporaneous AND d.approval_status='aprobado' AND d.status IN ('validado','conciliado') AND d.cfdi_status<>'cancelado' AND d.cfdi_type IN ('','I')),0),
 (SELECT count(*) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND d.status='requiere_revision'),
 (SELECT count(*) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND d.status='duplicado'),
 (SELECT count(*) FROM duplicate_reviews dr JOIN documents d ON d.id=dr.document_id JOIN batches b ON b.id=d.batch_id WHERE dr.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND dr.status='pendiente'),
 (SELECT count(*) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=$1 AND b.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND d.status='validado' AND d.cfdi_status<>'cancelado' AND d.cfdi_type IN ('','I') AND d.approval_status<>'rechazado' AND NOT (d.extemporaneous AND d.approval_status='pendiente')),
 COALESCE((SELECT sum(d.total_cents) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=$1 AND b.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND d.status='validado' AND d.cfdi_status<>'cancelado' AND d.cfdi_type IN ('','I') AND d.approval_status<>'rechazado' AND NOT (d.extemporaneous AND d.approval_status='pendiente')),0),
 (SELECT count(*) FROM bank_transactions t JOIN batches b ON b.id=t.batch_id WHERE t.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND t.status='sin_conciliar'),
 COALESCE((SELECT sum(t.amount_cents) FROM bank_transactions t JOIN batches b ON b.id=t.batch_id WHERE t.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND t.status='sin_conciliar'),0),
 COALESCE((SELECT sum(d.total_cents) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=$1 AND b.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND NOT d.extemporaneous AND d.status IN ('validado','conciliado') AND d.cfdi_status<>'cancelado' AND d.cfdi_type IN ('','I') AND d.approval_status<>'rechazado' AND NOT (d.extemporaneous AND d.approval_status='pendiente')),0),
 COALESCE((SELECT sum(-t.amount_cents) FROM bank_transactions t JOIN batches b ON b.id=t.batch_id WHERE t.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND t.amount_cents<0 AND t.status<>'ignorado'),0),
 COALESCE((SELECT sum(t.amount_cents) FROM bank_transactions t JOIN batches b ON b.id=t.batch_id WHERE t.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND t.amount_cents>0 AND t.status<>'ignorado'),0),
 COALESCE((SELECT sum(d.total_cents) FROM matches m JOIN documents d ON d.id=m.document_id JOIN batches b ON b.id=m.batch_id WHERE m.tenant_id=$1 AND d.tenant_id=$1 AND b.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND d.status IN ('validado','conciliado') AND d.cfdi_status<>'cancelado' AND d.cfdi_type IN ('','I') AND d.approval_status<>'rechazado' AND NOT (d.extemporaneous AND d.approval_status='pendiente')),0),
 (SELECT count(*) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND d.status<>'duplicado' AND d.missing_complement AND d.cfdi_status<>'cancelado' AND d.cfdi_type IN ('','I')),
 (SELECT count(*) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND d.status IN ('validado','conciliado') AND d.cfdi_status='cancelado'),
 (SELECT count(*) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND d.status<>'duplicado' AND (d.issued_at IS NULL OR d.issued_at > CURRENT_DATE)),
 COALESCE((SELECT sum(d.creditable_iva_cents) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=$1 AND b.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND d.status IN ('validado','conciliado') AND d.cfdi_status<>'cancelado' AND d.cfdi_type IN ('','I') AND d.approval_status<>'rechazado' AND NOT (d.extemporaneous AND d.approval_status='pendiente')),0),
 COALESCE((SELECT sum(d.pending_creditable_iva_cents) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=$1 AND b.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND d.status IN ('validado','conciliado') AND d.cfdi_status<>'cancelado' AND d.cfdi_type IN ('','I') AND d.approval_status<>'rechazado' AND NOT (d.extemporaneous AND d.approval_status='pendiente')),0),
 COALESCE((SELECT sum(d.non_creditable_iva_cents) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=$1 AND b.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND d.status IN ('validado','conciliado') AND d.cfdi_status<>'cancelado' AND d.cfdi_type IN ('','I') AND d.approval_status<>'rechazado' AND NOT (d.extemporaneous AND d.approval_status='pendiente')),0),
 COALESCE((SELECT sum(d.total_cents) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=$1 AND b.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND d.missing_complement AND d.status IN ('validado','conciliado') AND d.cfdi_status<>'cancelado' AND d.cfdi_type IN ('','I') AND d.approval_status<>'rechazado' AND NOT (d.extemporaneous AND d.approval_status='pendiente')),0),
 (SELECT count(*) FROM period_adjustments WHERE tenant_id=$1 AND target_year=$2 AND target_month=$3 AND status='pendiente'),
 COALESCE((SELECT sum(CASE WHEN kind='reverso_de_reverso' THEN amount_cents ELSE -amount_cents END) FROM period_adjustments WHERE tenant_id=$1 AND target_year=$2 AND target_month=$3 AND status='aprobado'),0),
 COALESCE((SELECT sum(CASE WHEN kind='reverso_de_reverso' THEN iva_cents ELSE -iva_cents END) FROM period_adjustments WHERE tenant_id=$1 AND target_year=$2 AND target_month=$3 AND status='aprobado'),0)
`, tenantID, year, month).Scan(
		&s.BatchesTotal, &s.BatchesOpen, &s.BatchesClosed, &s.DocumentsTotal,
		&s.ApprovalPending, &s.ExtemporaneousPending, &s.ExtemporaneousApproved, &s.ExtemporaneousCents,
		&s.ReviewDocs, &s.Duplicates, &s.DuplicateReviewPending, &s.UnmatchedDocs, &s.UnmatchedDocsCents,
		&s.UnmatchedTxns, &s.UnmatchedTxnsCents, &s.NormalDocsCents,
		&s.BankChargesCents, &s.BankCreditsCents, &s.MatchedCents,
		&s.PPDMissingComplement, &s.CFDICancelled, &s.NoDateOrFuture,
		&s.CreditableIVACents, &s.PendingCreditableIVACents, &s.NonCreditableIVACents, &s.PayablesCents, &s.ReversalPending, &s.ReversalsCents, &s.ReversalIVACents)
	if err != nil {
		return nil, mapErr(err)
	}
	s.DifferenceCents = (s.NormalDocsCents + s.ExtemporaneousCents) - s.BankChargesCents
	// Diferencia contra estado de cuenta por lote (solo lotes que lo capturaron).
	var diff *int64
	err = q.QueryRow(ctx, `
SELECT sum(x.diff) FROM (
  SELECT (b.opening_balance_cents
    + COALESCE((SELECT sum(t.amount_cents) FROM bank_transactions t WHERE t.batch_id=b.id AND t.tenant_id=b.tenant_id AND t.status<>'ignorado'),0)
    - b.statement_balance_cents) AS diff
  FROM batches b
  WHERE b.tenant_id=$1 AND b.period_year=$2 AND b.period_month=$3 AND b.statement_balance_cents IS NOT NULL
) x`, tenantID, year, month).Scan(&diff)
	if err != nil {
		return nil, mapErr(err)
	}
	if diff != nil {
		s.HasStatementDiff = true
		s.StatementDiffCents = *diff
	}
	return &s, nil
}

// PeriodSourceBalances: una línea por fuente activa. Apertura = saldo
// inicial del primer lote del periodo (o el de la fuente si no hay lote);
// movimientos = suma de movimientos bancarios/caja del periodo.
func (r ReconciliationRepo) PeriodSourceBalances(ctx context.Context, tenantID string, year, month int) ([]rec.PeriodBalance, error) {
	return periodSourceBalances(ctx, r.Pool, tenantID, year, month)
}

func periodSourceBalances(ctx context.Context, q querier, tenantID string, year, month int) ([]rec.PeriodBalance, error) {
	rows, err := q.Query(ctx, `
SELECT f.id, f.name, f.type, f.currency,
 COALESCE((SELECT b.opening_balance_cents FROM batches b
   WHERE b.tenant_id=$1 AND b.funding_source_id=f.id AND b.period_year=$2 AND b.period_month=$3
   ORDER BY b.created_at ASC LIMIT 1), f.opening_balance_cents),
 COALESCE((SELECT sum(t.amount_cents) FROM bank_transactions t JOIN batches b ON b.id=t.batch_id
   WHERE t.tenant_id=$1 AND b.funding_source_id=f.id AND b.period_year=$2 AND b.period_month=$3 AND t.status<>'ignorado'),0)
FROM funding_sources f
WHERE f.tenant_id=$1 AND f.active
ORDER BY f.created_at`, tenantID, year, month)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []rec.PeriodBalance{}
	for rows.Next() {
		var b rec.PeriodBalance
		var typ string
		if err := rows.Scan(&b.FundingSourceID, &b.FundingName, &typ, &b.Currency, &b.OpeningCents, &b.MovementsCents); err != nil {
			return nil, mapErr(err)
		}
		b.AccountKey = typ
		switch typ {
		case "caja_chica":
			b.AccountLabel = "Caja chica"
		case "tarjeta":
			b.AccountLabel = "Tarjeta"
		default:
			b.AccountLabel = "Banco"
		}
		if b.FundingName != "" {
			b.AccountLabel += " · " + b.FundingName
		}
		b.ClosingCents = b.ComputedClosing()
		out = append(out, b)
	}
	return out, rows.Err()
}

func (r ReconciliationRepo) ListPeriodBalances(ctx context.Context, tenantID, periodID string) ([]rec.PeriodBalance, error) {
	return listPeriodBalances(ctx, r.Pool, tenantID, periodID)
}

func listPeriodBalances(ctx context.Context, q querier, tenantID, periodID string) ([]rec.PeriodBalance, error) {
	rows, err := q.Query(ctx, `SELECT id,period_id,tenant_id,account_key,account_label,
		COALESCE(funding_source_id::text,''),funding_name,currency,opening_cents,movements_cents,adjustments_cents,closing_cents,note
		FROM period_balances WHERE tenant_id=$1 AND period_id=$2 ORDER BY account_key, funding_name`, tenantID, periodID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []rec.PeriodBalance{}
	for rows.Next() {
		var b rec.PeriodBalance
		if err := rows.Scan(&b.ID, &b.PeriodID, &b.TenantID, &b.AccountKey, &b.AccountLabel,
			&b.FundingSourceID, &b.FundingName, &b.Currency, &b.OpeningCents, &b.MovementsCents,
			&b.AdjustmentsCents, &b.ClosingCents, &b.Note); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func insertBalances(ctx context.Context, tx pgx.Tx, tenantID, periodID string, balances []rec.PeriodBalance) error {
	if _, err := tx.Exec(ctx, `DELETE FROM period_balances WHERE tenant_id=$1 AND period_id=$2`, tenantID, periodID); err != nil {
		return mapErr(err)
	}
	for _, b := range balances {
		cur := b.Currency
		if cur == "" {
			cur = "MXN"
		}
		if _, err := tx.Exec(ctx, `INSERT INTO period_balances(id,tenant_id,period_id,account_key,account_label,funding_source_id,funding_name,currency,opening_cents,movements_cents,adjustments_cents,closing_cents,note)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
			security.NewID(), tenantID, periodID, b.AccountKey, b.AccountLabel, uuidArg(b.FundingSourceID),
			b.FundingName, cur, b.OpeningCents, b.MovementsCents, b.AdjustmentsCents, b.ComputedClosing(), b.Note); err != nil {
			return mapErr(err)
		}
	}
	return nil
}

// CloseAccountingPeriodTx: un solo cierre gana aunque dos peticiones lleguen
// a la vez; saldos, estado y apertura del siguiente van en la misma
// transacción. Si el siguiente ya existe abierto, su apertura provisional
// se reemplaza por el arrastre definitivo; si ya cerró, conflicto.
func (r ReconciliationRepo) CloseAccountingPeriodTx(ctx context.Context, tenantID, periodID, actorID, reason string, balances []rec.PeriodBalance, next *rec.AccountingPeriod, nextOpening []rec.PeriodBalance) (*rec.AccountingPeriod, error) {
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout='15s'`); err != nil {
		return nil, mapErr(err)
	}
	var status string
	err = tx.QueryRow(ctx, `SELECT status FROM accounting_periods WHERE tenant_id=$1 AND id=$2 FOR UPDATE`, tenantID, periodID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, shared.ErrNotFound
	}
	if err != nil {
		return nil, mapErr(err)
	}
	if status == rec.PeriodClosed {
		return nil, shared.Conflict("ese periodo ya está cerrado")
	}
	// El siguiente no puede estar cerrado: cerraría la cadena al revés.
	var nextID, nextStatus string
	err = tx.QueryRow(ctx, `SELECT id,status FROM accounting_periods WHERE tenant_id=$1 AND period_year=$2 AND period_month=$3 FOR UPDATE`,
		tenantID, next.PeriodYear, next.PeriodMonth).Scan(&nextID, &nextStatus)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, mapErr(err)
	}
	if nextStatus == rec.PeriodClosed {
		return nil, shared.Conflict("el periodo siguiente ya está cerrado; reábrelo primero, en orden inverso, o registra el ajuste en el periodo abierto actual")
	}
	if err := insertBalances(ctx, tx, tenantID, periodID, balances); err != nil {
		return nil, err
	}
	ct, err := tx.Exec(ctx, `UPDATE accounting_periods SET status='cerrado', close_reason=$3,
		close_version=close_version+1, closed_by=$4::uuid, closed_at=now()
		WHERE tenant_id=$1 AND id=$2 AND status<>'cerrado'`, tenantID, periodID, reason, uuidArg(actorID))
	if err != nil {
		return nil, mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return nil, shared.Conflict("ese periodo ya está cerrado")
	}
	if nextID == "" {
		nextID = next.ID
		if _, err := tx.Exec(ctx, `INSERT INTO accounting_periods(id,tenant_id,period_year,period_month,status,opened_by)
			VALUES($1,$2,$3,$4,'abierto',$5)`, nextID, tenantID, next.PeriodYear, next.PeriodMonth, uuidArg(actorID)); err != nil {
			return nil, mapErr(err)
		}
	}
	if err := insertBalances(ctx, tx, tenantID, nextID, nextOpening); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, mapErr(err)
	}
	return r.GetAccountingPeriod(ctx, tenantID, nextID)
}

// CloseAccountingPeriodRecountTx es el cierre fail-closed: bloquea la
// fila del periodo FOR UPDATE (las escrituras con guard FOR SHARE de la
// migración 000020 esperan o ya confirmaron), RECALCULA stats, saldos
// por fuente y saldos previos dentro de la misma tx, deja que el
// servicio re-evalúe bloqueos/advertencias con esa foto (recount) y
// guarda exactamente esos saldos. Nada de snapshot calculado antes en
// otra conexión: si algo cambió entre la pantalla y el cierre, el
// recuento lo ve y el cierre se aborta sin guardar nada.
// Orden de candados: periodo -> siguiente -> fuentes (FOR SHARE).
func (r ReconciliationRepo) CloseAccountingPeriodRecountTx(ctx context.Context, tenantID, periodID, actorID, reason string, next *rec.AccountingPeriod, recount rec.PeriodCloseRecount) (*rec.AccountingPeriod, *rec.PeriodStats, []rec.PeriodBalance, error) {
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return nil, nil, nil, mapErr(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout='15s'`); err != nil {
		return nil, nil, nil, mapErr(err)
	}
	var status string
	var year, month int
	err = tx.QueryRow(ctx, `SELECT status,period_year,period_month FROM accounting_periods WHERE tenant_id=$1 AND id=$2 FOR UPDATE`, tenantID, periodID).Scan(&status, &year, &month)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil, shared.ErrNotFound
	}
	if err != nil {
		return nil, nil, nil, mapErr(err)
	}
	if status == rec.PeriodClosed {
		return nil, nil, nil, shared.Conflict("ese periodo ya está cerrado; no se cierra dos veces")
	}
	// Cierre en orden, revisado dentro de la tx: el anterior debe seguir
	// cerrado. Sin bloquearlo: si su reapertura está en curso, espera la
	// fila de este periodo (ya bloqueada) y al despertar verá cerrado y
	// abortará; si ya confirmó, aquí se ve y este cierre aborta.
	py, pm := rec.PrevPeriod(year, month)
	var prevID, prevStatus string
	err = tx.QueryRow(ctx, `SELECT id,status FROM accounting_periods WHERE tenant_id=$1 AND period_year=$2 AND period_month=$3`, tenantID, py, pm).Scan(&prevID, &prevStatus)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil, mapErr(err)
	}
	if prevID != "" && prevStatus != rec.PeriodClosed {
		return nil, nil, nil, shared.Validation("no se cierra fuera de orden: primero cierra " + rec.PeriodLabel(py, pm) + ", porque los saldos se arrastran en cadena")
	}
	// El siguiente no puede estar cerrado: cerraría la cadena al revés.
	var nextID, nextStatus string
	err = tx.QueryRow(ctx, `SELECT id,status FROM accounting_periods WHERE tenant_id=$1 AND period_year=$2 AND period_month=$3 FOR UPDATE`,
		tenantID, next.PeriodYear, next.PeriodMonth).Scan(&nextID, &nextStatus)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil, mapErr(err)
	}
	if nextStatus == rec.PeriodClosed {
		return nil, nil, nil, shared.Conflict("el periodo siguiente ya está cerrado; reábrelo primero, en orden inverso, o registra el ajuste en el periodo abierto actual")
	}
	// Fuentes en FOR SHARE: editar saldo inicial/límite/activa espera al
	// cierre o confirma antes y entra en el recuento; nunca a la mitad.
	frows, err := tx.Query(ctx, `SELECT id FROM funding_sources WHERE tenant_id=$1 ORDER BY id FOR SHARE`, tenantID)
	if err != nil {
		return nil, nil, nil, mapErr(err)
	}
	for frows.Next() {
		var fid string
		if err := frows.Scan(&fid); err != nil {
			frows.Close()
			return nil, nil, nil, mapErr(err)
		}
	}
	frows.Close()
	if err := frows.Err(); err != nil {
		return nil, nil, nil, mapErr(err)
	}
	stats, err := periodStats(ctx, tx, tenantID, year, month)
	if err != nil {
		return nil, nil, nil, err
	}
	sources, err := periodSourceBalances(ctx, tx, tenantID, year, month)
	if err != nil {
		return nil, nil, nil, err
	}
	var prevBalances []rec.PeriodBalance
	if prevID != "" {
		prevBalances, err = listPeriodBalances(ctx, tx, tenantID, prevID)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	balances, err := recount(stats, sources, prevBalances)
	if err != nil {
		return nil, nil, nil, err
	}
	nextOpening := rec.OpeningFromPrevious(balances, next.PeriodYear, next.PeriodMonth)
	if err := insertBalances(ctx, tx, tenantID, periodID, balances); err != nil {
		return nil, nil, nil, err
	}
	ct, err := tx.Exec(ctx, `UPDATE accounting_periods SET status='cerrado', close_reason=$3,
		close_version=close_version+1, closed_by=$4::uuid, closed_at=now()
		WHERE tenant_id=$1 AND id=$2 AND status<>'cerrado'`, tenantID, periodID, reason, uuidArg(actorID))
	if err != nil {
		return nil, nil, nil, mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return nil, nil, nil, shared.Conflict("ese periodo ya está cerrado; no se cierra dos veces")
	}
	if nextID == "" {
		nextID = next.ID
		if _, err := tx.Exec(ctx, `INSERT INTO accounting_periods(id,tenant_id,period_year,period_month,status,opened_by)
			VALUES($1,$2,$3,$4,'abierto',$5)`, nextID, tenantID, next.PeriodYear, next.PeriodMonth, uuidArg(actorID)); err != nil {
			return nil, nil, nil, mapErr(err)
		}
	}
	if err := insertBalances(ctx, tx, tenantID, nextID, nextOpening); err != nil {
		return nil, nil, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, nil, mapErr(err)
	}
	opened, err := r.GetAccountingPeriod(ctx, tenantID, nextID)
	if err != nil {
		return nil, nil, nil, err
	}
	return opened, stats, balances, nil
}
