package postgres

import (
	"context"

	apprec "expense-reconciler-go/internal/application/reconciliation"
)

// BoardRows: una fila por fuente activa y lote del periodo (la fuente sin
// lote sale en ceros). Tenant explícito en cada subconsulta: el tablero
// nunca suma datos de otra empresa aunque un id se repita.
// Predicado "cuenta": espejo de countsInTotal (ver PATCH documents-total).
func (r ReconciliationRepo) BoardRows(ctx context.Context, tenantID string, year, month int) ([]apprec.BoardRow, error) {
	const counts = `d.status IN ('validado','conciliado') AND d.approval_status<>'rechazado'
		AND NOT (d.extemporaneous AND d.approval_status='pendiente')`
	rows, err := r.Pool.Query(ctx, `
SELECT f.id, f.name, f.type, f.bank, f.last4, f.fixed_fund_cents,
  COALESCE(b.id::text,''), COALESCE(b.folio,''), COALESCE(b.status,''),
  COALESCE(b.opening_balance_cents,0), b.statement_balance_cents,
  COALESCE((SELECT sum(-t.amount_cents) FROM bank_transactions t
    WHERE t.tenant_id=$1 AND t.batch_id=b.id AND t.amount_cents<0 AND t.status<>'ignorado'),0),
  COALESCE((SELECT sum(t.amount_cents) FROM bank_transactions t
    WHERE t.tenant_id=$1 AND t.batch_id=b.id AND t.amount_cents>0 AND t.status<>'ignorado'),0),
  COALESCE((SELECT sum(d.total_cents) FROM matches m JOIN documents d ON d.id=m.document_id
    WHERE m.tenant_id=$1 AND m.batch_id=b.id AND d.tenant_id=$1 AND `+counts+`),0),
  COALESCE((SELECT sum(d.total_cents) FROM documents d
    WHERE d.tenant_id=$1 AND d.batch_id=b.id AND `+counts+`),0),
  COALESCE((SELECT sum(d.total_cents) FROM documents d
    WHERE d.tenant_id=$1 AND d.batch_id=b.id AND NOT (`+counts+`)),0),
  (SELECT count(*) FROM documents d
    WHERE d.tenant_id=$1 AND d.batch_id=b.id AND NOT (`+counts+`)),
  COALESCE((SELECT sum(d.total_cents) FROM documents d
    WHERE d.tenant_id=$1 AND d.batch_id=b.id AND d.status='validado' AND `+counts+`),0),
  COALESCE((SELECT sum(d.total_cents) FROM documents d
    WHERE d.tenant_id=$1 AND d.batch_id=b.id AND d.approval_status='aprobado' AND `+counts+`),0),
  COALESCE((SELECT sum(d.total_cents) FROM documents d
    WHERE d.tenant_id=$1 AND d.batch_id=b.id
      AND d.status IN ('pendiente','requiere_revision') AND d.approval_status<>'rechazado'),0),
  (SELECT count(*) FROM bank_transactions t
    WHERE t.tenant_id=$1 AND t.batch_id=b.id AND t.amount_cents<0 AND t.status='sin_conciliar'),
  (SELECT count(*) FROM documents d
    WHERE d.tenant_id=$1 AND d.batch_id=b.id
      AND ((d.status='validado' AND `+counts+`) OR d.status IN ('pendiente','requiere_revision')))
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
			&r.FixedFundCents, &r.BatchID, &r.Folio, &r.BatchStatus,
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
