package postgres

import (
	"context"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

// OperationSnapshot: conteos de estado real para onboarding/resumen.
// Todo filtrado por tenant_id=$1 (empresa del token). Solo lectura.
func (r ReconciliationRepo) OperationSnapshot(ctx context.Context, tenantID string) (*rec.OperationSnapshot, error) {
	var s rec.OperationSnapshot
	const sinFondos = `(review_reason ILIKE 'Sin fondos suficientes%' OR approval_reason ILIKE 'Sin fondos suficientes%')`
	err := r.Pool.QueryRow(ctx, `
		SELECT
		  COALESCE((SELECT name FROM tenants WHERE id=$1),''),
		  COALESCE((SELECT rfc FROM tenants WHERE id=$1),''),
		  COALESCE((SELECT approval_limit_cents FROM tenants WHERE id=$1),0),
		  (SELECT count(*) FROM users WHERE tenant_id=$1 AND active AND role='admin'),
		  (SELECT count(*) FROM users WHERE tenant_id=$1 AND active AND role='contador'),
		  (SELECT count(*) FROM users WHERE tenant_id=$1 AND active AND role='digitalizador'),
		  (SELECT count(*) FROM users WHERE tenant_id=$1 AND active),
		  (SELECT count(*) FROM funding_sources WHERE tenant_id=$1 AND active),
		  (SELECT count(*) FROM funding_sources WHERE tenant_id=$1 AND active AND type='banco'),
		  (SELECT count(*) FROM funding_sources WHERE tenant_id=$1 AND active AND type='caja_chica'),
		  (SELECT count(*) FROM batches WHERE tenant_id=$1 AND status<>'cerrado'),
		  (SELECT count(*) FROM batches WHERE tenant_id=$1),
		  (SELECT count(*) FROM documents WHERE tenant_id=$1 AND status<>'duplicado' AND duplicate_of IS NULL),
		  (SELECT count(*) FROM documents WHERE tenant_id=$1 AND status='requiere_revision' AND duplicate_of IS NULL),
		  (SELECT count(*) FROM documents WHERE tenant_id=$1 AND (status='duplicado' OR duplicate_of IS NOT NULL)),
		  (SELECT count(*) FROM documents WHERE tenant_id=$1 AND status='conciliado'),
		  (SELECT count(*) FROM bank_transactions WHERE tenant_id=$1),
		  (SELECT count(*) FROM bank_transactions WHERE tenant_id=$1 AND status='sin_conciliar'),
		  (SELECT count(*) FROM bank_statements WHERE tenant_id=$1),
		  (SELECT count(*) FROM matches WHERE tenant_id=$1),
		  (SELECT count(*) FROM accounting_periods WHERE tenant_id=$1 AND status<>'cerrado'),
		  (SELECT count(*) FROM accounting_periods WHERE tenant_id=$1 AND status='cerrado'),
		  (SELECT count(*) FROM documents WHERE tenant_id=$1 AND approval_status='pendiente' AND status<>'duplicado' AND duplicate_of IS NULL)
		    + (SELECT count(*) FROM duplicate_reviews WHERE tenant_id=$1 AND status='pendiente')
		    + (SELECT count(*) FROM period_adjustments WHERE tenant_id=$1 AND status='pendiente'),
		  (SELECT count(*) FROM documents WHERE tenant_id=$1 AND approval_status='pendiente' AND status<>'duplicado' AND duplicate_of IS NULL AND extemporaneous),
		  (SELECT count(*) FROM documents WHERE tenant_id=$1 AND approval_status='pendiente' AND status<>'duplicado' AND duplicate_of IS NULL AND `+sinFondos+`),
		  (SELECT count(*) FROM documents WHERE tenant_id=$1 AND approval_status='pendiente' AND status<>'duplicado' AND duplicate_of IS NULL AND NOT extemporaneous AND NOT `+sinFondos+`),
		  (SELECT count(*) FROM duplicate_reviews WHERE tenant_id=$1 AND status='pendiente'),
		  (SELECT count(*) FROM period_adjustments WHERE tenant_id=$1 AND status='pendiente'),
		  (SELECT count(*) FROM documents WHERE tenant_id=$1 AND approval_status='pendiente' AND status<>'duplicado' AND duplicate_of IS NULL AND created_at < now() - interval '3 days')
		    + (SELECT count(*) FROM duplicate_reviews WHERE tenant_id=$1 AND status='pendiente' AND created_at < now() - interval '3 days')
		    + (SELECT count(*) FROM period_adjustments WHERE tenant_id=$1 AND status='pendiente' AND created_at < now() - interval '3 days'),
		  (SELECT count(*) FROM documents WHERE tenant_id=$1 AND approval_status='pendiente' AND status<>'duplicado' AND duplicate_of IS NULL AND created_at < now() - interval '7 days')
		    + (SELECT count(*) FROM duplicate_reviews WHERE tenant_id=$1 AND status='pendiente' AND created_at < now() - interval '7 days')
		    + (SELECT count(*) FROM period_adjustments WHERE tenant_id=$1 AND status='pendiente' AND created_at < now() - interval '7 days'),
		  COALESCE((SELECT sum(total_cents) FROM documents WHERE tenant_id=$1 AND approval_status='pendiente' AND status<>'duplicado' AND duplicate_of IS NULL),0)
		    + COALESCE((SELECT sum(d.total_cents) FROM duplicate_reviews dr JOIN documents d ON d.id=dr.document_id AND d.tenant_id=dr.tenant_id WHERE dr.tenant_id=$1 AND dr.status='pendiente'),0)
		    + COALESCE((SELECT sum(amount_cents) FROM period_adjustments WHERE tenant_id=$1 AND status='pendiente'),0),
		  (SELECT min(created_at) FROM (
		     SELECT created_at FROM documents WHERE tenant_id=$1 AND approval_status='pendiente' AND status<>'duplicado' AND duplicate_of IS NULL
		     UNION ALL SELECT created_at FROM duplicate_reviews WHERE tenant_id=$1 AND status='pendiente'
		     UNION ALL SELECT created_at FROM period_adjustments WHERE tenant_id=$1 AND status='pendiente'
		   ) pendientes),
		  (SELECT count(*) FROM catalog_items WHERE tenant_id=$1 AND active),
		  (SELECT count(*) FROM efos_entries WHERE tenant_id=$1)
	`, tenantID).Scan(
		&s.TenantName, &s.TenantRFC, &s.ApprovalLimitCents,
		&s.ActiveAdmins, &s.ActiveContadores, &s.ActiveDigitalizadores, &s.ActiveUsers,
		&s.ActiveFunding, &s.BankFunding, &s.CashFunding,
		&s.OpenBatches, &s.TotalBatches,
		&s.Documents, &s.DocumentsReview, &s.DocumentsDuplicate, &s.DocumentsMatched,
		&s.Transactions, &s.TransactionsUnmatched, &s.BankStatements, &s.Matches,
		&s.OpenPeriods, &s.ClosedPeriods,
		&s.PendingApprovals, &s.PendingExtemporaneo, &s.PendingSinFondos, &s.PendingGasto,
		&s.PendingNoDuplicado, &s.PendingReverso,
		&s.PendingOver3Days, &s.PendingOver7Days, &s.PendingTotalCents, &s.OldestPendingAt,
		&s.CatalogItems, &s.EFOSEntries,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	if s.TenantName == "" && s.TenantRFC == "" {
		return nil, shared.ErrNotFound
	}
	return &s, nil
}
