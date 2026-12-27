package postgres

import (
	"context"

	apprec "expense-reconciler-go/internal/application/reconciliation"
)

// BoardRows: una fila por fuente activa y lote del periodo (la fuente sin
// lote sale en ceros). Tenant explícito en cada subconsulta: el tablero
// nunca suma datos de otra empresa aunque un id se repita.
// Predicado "cuenta": espejo SQL de rec.Document.CountsInTotal
// (incluye nunca CFDI cancelado; el cancelado sale en excluidos).
func (r ReconciliationRepo) BoardRows(ctx context.Context, tenantID string, year, month int) ([]apprec.BoardRow, error) {
	const counts = `d.status IN ('validado','conciliado') AND d.cfdi_status<>'cancelado' AND d.cfdi_type IN ('','I') AND d.approval_status<>'rechazado'
		AND NOT (d.extemporaneous AND d.approval_status='pendiente')`
	rows, err := r.Pool.Query(ctx, `
SELECT f.id, f.name, f.type, f.bank, f.last4, f.responsible_name, f.fixed_fund_cents, f.credit_limit_cents, f.opening_balance_cents,
  COALESCE(b.id::text,''), COALESCE(b.folio,''), COALESCE(b.status,''),
  COALESCE(b.opening_balance_cents,0), b.statement_balance_cents,
  COALESCE((SELECT sum(-t.amount_cents) FROM bank_transactions t
    WHERE t.tenant_id=$1 AND t.batch_id=b.id AND t.amount_cents<0 AND t.status<>'ignorado'),0),
  COALESCE((SELECT sum(t.amount_cents) FROM bank_transactions t
    WHERE t.tenant_id=$1 AND t.batch_id=b.id AND t.amount_cents>0 AND t.status<>'ignorado'),0),
  COALESCE((SELECT sum(m.allocated_cents) FROM matches m JOIN documents d ON d.id=m.document_id
    WHERE m.tenant_id=$1 AND d.tenant_id=$1 AND EXISTS (SELECT 1 FROM batches db WHERE db.id=d.batch_id AND db.tenant_id=$1 AND db.period_year=$2 AND db.period_month=$3 AND COALESCE(d.funding_source_id,db.funding_source_id)=f.id) AND `+counts+`),0),
  COALESCE((SELECT sum(d.total_cents) FROM documents d
    WHERE d.tenant_id=$1 AND EXISTS (SELECT 1 FROM batches db WHERE db.id=d.batch_id AND db.tenant_id=$1 AND db.period_year=$2 AND db.period_month=$3 AND COALESCE(d.funding_source_id,db.funding_source_id)=f.id) AND `+counts+`),0),
  COALESCE((SELECT sum(d.total_cents) FROM documents d
    WHERE d.tenant_id=$1 AND EXISTS (SELECT 1 FROM batches db WHERE db.id=d.batch_id AND db.tenant_id=$1 AND db.period_year=$2 AND db.period_month=$3 AND COALESCE(d.funding_source_id,db.funding_source_id)=f.id) AND NOT (`+counts+`)),0),
  (SELECT count(*) FROM documents d
    WHERE d.tenant_id=$1 AND EXISTS (SELECT 1 FROM batches db WHERE db.id=d.batch_id AND db.tenant_id=$1 AND db.period_year=$2 AND db.period_month=$3 AND COALESCE(d.funding_source_id,db.funding_source_id)=f.id) AND NOT (`+counts+`)),
  COALESCE((SELECT sum(d.total_cents - COALESCE((SELECT sum(m.allocated_cents) FROM matches m WHERE m.document_id=d.id AND m.tenant_id=$1),0)) FROM documents d
    WHERE d.tenant_id=$1 AND EXISTS (SELECT 1 FROM batches db WHERE db.id=d.batch_id AND db.tenant_id=$1 AND db.period_year=$2 AND db.period_month=$3 AND COALESCE(d.funding_source_id,db.funding_source_id)=f.id) AND d.status='validado' AND `+counts+`),0),
  COALESCE((SELECT sum(d.total_cents) FROM documents d
    WHERE d.tenant_id=$1 AND EXISTS (SELECT 1 FROM batches db WHERE db.id=d.batch_id AND db.tenant_id=$1 AND db.period_year=$2 AND db.period_month=$3 AND COALESCE(d.funding_source_id,db.funding_source_id)=f.id) AND d.approval_status='aprobado' AND `+counts+`),0),
  COALESCE((SELECT sum(d.total_cents) FROM documents d
    WHERE d.tenant_id=$1 AND EXISTS (SELECT 1 FROM batches db WHERE db.id=d.batch_id AND db.tenant_id=$1 AND db.period_year=$2 AND db.period_month=$3 AND COALESCE(d.funding_source_id,db.funding_source_id)=f.id)
      AND d.status IN ('pendiente','requiere_revision') AND d.cfdi_status<>'cancelado' AND d.approval_status<>'rechazado'),0),
  (SELECT count(*) FROM bank_transactions t
    WHERE t.tenant_id=$1 AND t.batch_id=b.id AND t.amount_cents<0 AND t.status='sin_conciliar'),
  (SELECT count(*) FROM documents d
    WHERE d.tenant_id=$1 AND EXISTS (SELECT 1 FROM batches db WHERE db.id=d.batch_id AND db.tenant_id=$1 AND db.period_year=$2 AND db.period_month=$3 AND COALESCE(d.funding_source_id,db.funding_source_id)=f.id)
      AND ((d.status='validado' AND `+counts+`) OR (d.status IN ('pendiente','requiere_revision') AND d.cfdi_status<>'cancelado')))
FROM funding_sources f
LEFT JOIN batches b ON b.funding_source_id=f.id AND b.tenant_id=$1
  AND b.period_year=$2 AND b.period_month=$3
WHERE f.tenant_id=$1 AND f.active
ORDER BY f.created_at, b.created_at`, tenantID, year, month)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []apprec.BoardRow{}
	for rows.Next() {
		var r apprec.BoardRow
		if err := rows.Scan(&r.FundingID, &r.FundingName, &r.FundingType, &r.Bank, &r.Last4,
			&r.ResponsibleName, &r.FixedFundCents, &r.CreditLimitCents, &r.SourceOpeningCents, &r.BatchID, &r.Folio, &r.BatchStatus,
			&r.OpeningBalanceCents, &r.StatementBalanceCents,
			&r.CargosCents, &r.AbonosCents, &r.MatchedCents,
			&r.DocumentsTotalCents, &r.DocumentsExcludedCents, &r.DocumentsExcludedCount,
			&r.SinCargoCents, &r.ComprobadoAprobadoCents, &r.ValesPorComprobarCents,
			&r.CargosSinComprobanteCount, &r.TransitDocCount); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
