package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

const adjustmentCols = `id,tenant_id,document_id,COALESCE(original_adjustment_id::text,''),kind,status,
origin_year,origin_month,target_year,target_month,amount_cents,iva_cents,reason,effect,
COALESCE(created_by::text,''),created_by_name,COALESCE(approved_by::text,''),approved_by_name,
approved_at,approval_reason,created_at`

func scanAdjustment(row pgx.Row) (*rec.PeriodAdjustment, error) {
	var a rec.PeriodAdjustment
	err := row.Scan(&a.ID, &a.TenantID, &a.DocumentID, &a.OriginalAdjustmentID, &a.Kind, &a.Status,
		&a.OriginYear, &a.OriginMonth, &a.TargetYear, &a.TargetMonth, &a.AmountCents, &a.IVACents,
		&a.Reason, &a.Effect, &a.CreatedBy, &a.CreatedByName, &a.ApprovedBy, &a.ApprovedByName,
		&a.ApprovedAt, &a.ApprovalReason, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, shared.ErrNotFound
	}
	if err != nil {
		return nil, mapErr(err)
	}
	a.OriginPeriod = rec.PeriodCode(a.OriginYear, a.OriginMonth)
	a.TargetPeriod = rec.PeriodCode(a.TargetYear, a.TargetMonth)
	return &a, nil
}

func (r ReconciliationRepo) CreatePeriodAdjustment(ctx context.Context, a *rec.PeriodAdjustment) error {
	_, err := r.Pool.Exec(ctx, `INSERT INTO period_adjustments(id,tenant_id,document_id,original_adjustment_id,kind,status,
		origin_year,origin_month,target_year,target_month,amount_cents,iva_cents,reason,effect,created_by,created_by_name)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)`,
		a.ID, a.TenantID, a.DocumentID, uuidArg(a.OriginalAdjustmentID), a.Kind, a.Status,
		a.OriginYear, a.OriginMonth, a.TargetYear, a.TargetMonth, a.AmountCents, a.IVACents,
		a.Reason, a.Effect, uuidArg(a.CreatedBy), a.CreatedByName)
	return mapErr(err)
}

func (r ReconciliationRepo) GetPeriodAdjustment(ctx context.Context, tenantID, id string) (*rec.PeriodAdjustment, error) {
	return scanAdjustment(r.Pool.QueryRow(ctx, `SELECT `+adjustmentCols+` FROM period_adjustments WHERE tenant_id=$1 AND id=$2`, tenantID, id))
}

func (r ReconciliationRepo) ListPeriodAdjustments(ctx context.Context, tenantID string, targetYear, targetMonth int) ([]rec.PeriodAdjustment, error) {
	q := `SELECT ` + adjustmentCols + ` FROM period_adjustments WHERE tenant_id=$1`
	args := []any{tenantID}
	if targetYear > 0 && targetMonth > 0 {
		q += ` AND target_year=$2 AND target_month=$3`
		args = append(args, targetYear, targetMonth)
	}
	q += ` ORDER BY created_at DESC LIMIT 200`
	rows, err := r.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []rec.PeriodAdjustment{}
	for rows.Next() {
		a, err := scanAdjustment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

func (r ReconciliationRepo) UpdatePeriodAdjustmentApproval(ctx context.Context, tenantID, id, status, approverID, approverName, reason string) error {
	ct, err := r.Pool.Exec(ctx, `UPDATE period_adjustments SET status=$3, approved_by=$4::uuid,
		approved_by_name=$5, approved_at=now(), approval_reason=$6
		WHERE tenant_id=$1 AND id=$2 AND status='pendiente'`,
		tenantID, id, status, uuidArg(approverID), approverName, reason)
	if err == nil && ct.RowsAffected() == 0 {
		return shared.Conflict("ese reverso ya fue decidido o no existe")
	}
	return mapErr(err)
}

// ApprovedReversalCents: suma aprobada contra un documento (o contra un
// reverso, para reverso de reverso). Incluye pendientes para no prometer
// dos veces el mismo importe.
func (r ReconciliationRepo) ApprovedReversalCents(ctx context.Context, tenantID, documentID, originalAdjustmentID string) (int64, error) {
	var sum int64
	var err error
	if originalAdjustmentID != "" {
		err = r.Pool.QueryRow(ctx, `SELECT COALESCE(sum(amount_cents),0) FROM period_adjustments
			WHERE tenant_id=$1 AND original_adjustment_id=$2 AND status IN ('pendiente','aprobado')`,
			tenantID, originalAdjustmentID).Scan(&sum)
	} else {
		err = r.Pool.QueryRow(ctx, `SELECT COALESCE(sum(amount_cents),0) FROM period_adjustments
			WHERE tenant_id=$1 AND document_id=$2 AND kind='reverso' AND status IN ('pendiente','aprobado')`,
			tenantID, documentID).Scan(&sum)
	}
	return sum, mapErr(err)
}

func (r ReconciliationRepo) CreateAnnualClose(ctx context.Context, ac *rec.AnnualClose) error {
	_, err := r.Pool.Exec(ctx, `INSERT INTO annual_closes(id,tenant_id,year,status,reason,closed_by,closed_by_name)
		VALUES($1,$2,$3,'cerrado',$4,$5,$6)`, ac.ID, ac.TenantID, ac.Year, ac.Reason, uuidArg(ac.ClosedBy), ac.ClosedByName)
	return mapErr(err)
}

func (r ReconciliationRepo) GetAnnualClose(ctx context.Context, tenantID string, year int) (*rec.AnnualClose, error) {
	var ac rec.AnnualClose
	err := r.Pool.QueryRow(ctx, `SELECT id,tenant_id,year,status,reason,COALESCE(closed_by::text,''),closed_by_name,closed_at,created_at
		FROM annual_closes WHERE tenant_id=$1 AND year=$2`, tenantID, year).
		Scan(&ac.ID, &ac.TenantID, &ac.Year, &ac.Status, &ac.Reason, &ac.ClosedBy, &ac.ClosedByName, &ac.ClosedAt, &ac.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, shared.ErrNotFound
	}
	if err != nil {
		return nil, mapErr(err)
	}
	return &ac, nil
}
