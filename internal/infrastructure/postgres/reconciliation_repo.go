package postgres

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/infrastructure/security"
)

type ReconciliationRepo struct{ Pool *pgxpool.Pool }

// ---- Funding ----
func (r ReconciliationRepo) CreateFunding(ctx context.Context, f *rec.FundingSource) error {
	_, err := r.Pool.Exec(ctx, `INSERT INTO funding_sources(id,tenant_id,name,type,bank,last4,currency,opening_balance_cents,fixed_fund_cents,credit_limit_cents,responsible_name,active) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		f.ID, f.TenantID, f.Name, f.Type, f.Bank, f.Last4, f.Currency, f.OpeningBalanceCents, f.FixedFundCents, f.CreditLimitCents, f.ResponsibleName, f.Active)
	return mapErr(err)
}

const fundingCols = `id,tenant_id,name,type,bank,last4,currency,opening_balance_cents,fixed_fund_cents,credit_limit_cents,responsible_name,active,created_at,
COALESCE((SELECT sum(t.amount_cents) FROM bank_transactions t JOIN batches b ON b.id=t.batch_id WHERE b.funding_source_id=funding_sources.id AND t.tenant_id=funding_sources.tenant_id AND b.tenant_id=funding_sources.tenant_id AND t.amount_cents>0 AND t.status<>'ignorado'),0),
COALESCE((SELECT sum(-t.amount_cents) FROM bank_transactions t JOIN batches b ON b.id=t.batch_id WHERE b.funding_source_id=funding_sources.id AND t.tenant_id=funding_sources.tenant_id AND b.tenant_id=funding_sources.tenant_id AND t.amount_cents<0 AND t.status<>'ignorado'),0),
COALESCE((SELECT sum(m.allocated_cents) FROM matches m JOIN documents d ON d.id=m.document_id JOIN batches b ON b.id=d.batch_id WHERE m.tenant_id=funding_sources.tenant_id AND d.tenant_id=funding_sources.tenant_id AND COALESCE(d.funding_source_id,b.funding_source_id)=funding_sources.id AND d.status IN ('validado','conciliado') AND d.cfdi_status<>'cancelado' AND d.approval_status<>'rechazado' AND NOT (d.extemporaneous AND d.approval_status='pendiente')),0),
COALESCE((SELECT sum(d.total_cents - COALESCE((SELECT sum(m.allocated_cents) FROM matches m WHERE m.document_id=d.id AND m.tenant_id=d.tenant_id),0)) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=funding_sources.tenant_id AND COALESCE(d.funding_source_id,b.funding_source_id)=funding_sources.id AND d.status='validado' AND d.cfdi_status<>'cancelado' AND d.approval_status<>'rechazado' AND NOT (d.extemporaneous AND d.approval_status='pendiente')),0),
COALESCE((SELECT sum(d.total_cents) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=funding_sources.tenant_id AND COALESCE(d.funding_source_id,b.funding_source_id)=funding_sources.id AND d.status IN ('validado','conciliado') AND d.cfdi_status<>'cancelado' AND d.approval_status<>'rechazado' AND NOT (d.extemporaneous AND d.approval_status='pendiente')),0),
COALESCE((SELECT sum(d.total_cents) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=funding_sources.tenant_id AND COALESCE(d.funding_source_id,b.funding_source_id)=funding_sources.id AND d.status IN ('validado','conciliado') AND d.cfdi_status<>'cancelado' AND d.approval_status<>'rechazado' AND NOT (d.extemporaneous AND d.approval_status='pendiente') AND d.approval_status='aprobado'),0),
COALESCE((SELECT sum(d.total_cents) FROM documents d JOIN batches b ON b.id=d.batch_id WHERE d.tenant_id=funding_sources.tenant_id AND COALESCE(d.funding_source_id,b.funding_source_id)=funding_sources.id AND d.status IN ('pendiente','requiere_revision') AND d.approval_status<>'rechazado'),0)`

func scanFunding(row pgx.Row) (*rec.FundingSource, error) {
	var f rec.FundingSource
	err := row.Scan(&f.ID, &f.TenantID, &f.Name, &f.Type, &f.Bank, &f.Last4, &f.Currency, &f.OpeningBalanceCents, &f.FixedFundCents, &f.CreditLimitCents, &f.ResponsibleName, &f.Active, &f.CreatedAt, &f.EntradasCents, &f.CargosCents, &f.MatchedCents, &f.SinCargoCents, &f.ComprobadoCents, &f.ComprobadoAprobadoCents, &f.PorComprobarCents)
	if err == nil {
		f.ComputeLiveBalances()
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, shared.ErrNotFound
	}
	return &f, mapErr(err)
}
func (r ReconciliationRepo) ListFunding(ctx context.Context, tenantID string) ([]rec.FundingSource, error) {
	rows, err := r.Pool.Query(ctx, `SELECT `+fundingCols+` FROM funding_sources WHERE tenant_id=$1 ORDER BY created_at`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []rec.FundingSource{}
	for rows.Next() {
		f, err := scanFunding(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *f)
	}
	return out, rows.Err()
}
func (r ReconciliationRepo) GetFunding(ctx context.Context, tenantID, id string) (*rec.FundingSource, error) {
	return scanFunding(r.Pool.QueryRow(ctx, `SELECT `+fundingCols+` FROM funding_sources WHERE tenant_id=$1 AND id=$2`, tenantID, id))
}

// LockFundingSources serializa por fuente todo camino que consume
// fondos (aprobar, capturar, subir, editar, releer, verificar SAT,
// restaurar no-duplicado): candado advisory de transacción por
// tenant+fuente, en orden por id si son varias (cambio de fuente), con
// lock_timeout. Quien espera, al despertar re-lee los agregados ya con
// el consumo anterior confirmado; si el candado no se obtiene, error y
// no se aprueba ni valida nada (fail-closed). El release hace rollback
// de la tx del candado: la escritura del comprobante ya confirmó por
// su propia conexión antes de soltarlo.
func (r ReconciliationRepo) LockFundingSources(ctx context.Context, tenantID string, sourceIDs []string) (func(), error) {
	seen := map[string]bool{}
	ids := []string{}
	for _, id := range sourceIDs {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return func() {}, nil
	}
	sort.Strings(ids)
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout='10s'`); err != nil {
		_ = tx.Rollback(ctx)
		return nil, mapErr(err)
	}
	for _, id := range ids {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, tenantID+":"+id); err != nil {
			_ = tx.Rollback(ctx)
			return nil, mapErr(err)
		}
	}
	return func() { _ = tx.Rollback(context.Background()) }, nil
}

// UpdateFunding toma el mismo candado de la fuente: bajar el límite o
// el saldo inicial no puede cruzarse con una aprobación en curso que
// ya leyó el disponible anterior.
func (r ReconciliationRepo) UpdateFunding(ctx context.Context, f *rec.FundingSource) error {
	release, err := r.LockFundingSources(ctx, f.TenantID, []string{f.ID})
	if err != nil {
		return err
	}
	defer release()
	ct, err := r.Pool.Exec(ctx, `UPDATE funding_sources SET name=$3,type=$4,bank=$5,last4=$6,currency=$7,opening_balance_cents=$8,fixed_fund_cents=$9,credit_limit_cents=$10,responsible_name=$11,active=$12 WHERE tenant_id=$1 AND id=$2`,
		f.TenantID, f.ID, f.Name, f.Type, f.Bank, f.Last4, f.Currency, f.OpeningBalanceCents, f.FixedFundCents, f.CreditLimitCents, f.ResponsibleName, f.Active)
	if err == nil && ct.RowsAffected() == 0 {
		return shared.ErrNotFound
	}
	return mapErr(err)
}

// ---- Batches ----
const batchSelect = `SELECT b.id,b.tenant_id,b.folio,b.period_year,b.period_month,b.status,b.funding_source_id,
COALESCE(f.name,''),b.expected_total_cents,
COALESCE((SELECT sum(d.total_cents) FROM documents d WHERE d.batch_id=b.id AND d.tenant_id=b.tenant_id AND COALESCE(d.funding_source_id,b.funding_source_id)=b.funding_source_id AND d.status IN ('validado','conciliado') AND d.cfdi_status<>'cancelado' AND d.approval_status<>'rechazado' AND NOT (d.extemporaneous AND d.approval_status='pendiente')),0),
COALESCE((SELECT sum(-t.amount_cents) FROM bank_transactions t WHERE t.batch_id=b.id AND t.tenant_id=b.tenant_id AND t.amount_cents<0 AND t.status<>'ignorado'),0),
COALESCE((SELECT sum(m.allocated_cents) FROM matches m JOIN documents d ON d.id=m.document_id WHERE m.batch_id=b.id AND m.tenant_id=b.tenant_id AND d.tenant_id=b.tenant_id AND COALESCE(d.funding_source_id,b.funding_source_id)=b.funding_source_id AND d.status IN ('validado','conciliado') AND d.cfdi_status<>'cancelado' AND d.approval_status<>'rechazado' AND NOT (d.extemporaneous AND d.approval_status='pendiente')),0),
b.parent_batch_id,b.is_complementary,b.close_reason,b.opening_balance_cents,b.statement_balance_cents,b.created_at
FROM batches b LEFT JOIN funding_sources f ON f.id=b.funding_source_id AND f.tenant_id=b.tenant_id`

func scanBatch(row pgx.Row) (*rec.Batch, error) {
	var b rec.Batch
	err := row.Scan(&b.ID, &b.TenantID, &b.Folio, &b.PeriodYear, &b.PeriodMonth, &b.Status, &b.FundingSourceID,
		&b.FundingSourceName, &b.ExpectedTotalCents, &b.DocumentsTotalCents, &b.BankTotalCents, &b.MatchedTotalCents,
		&b.ParentBatchID, &b.IsComplementary, &b.CloseReason, &b.OpeningBalanceCents, &b.StatementBalanceCents, &b.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, shared.ErrNotFound
	}
	b.DifferenceCents = b.DocumentsTotalCents - b.BankTotalCents
	return &b, mapErr(err)
}
func (r ReconciliationRepo) CreateBatch(ctx context.Context, b *rec.Batch) error {
	_, err := r.Pool.Exec(ctx, `INSERT INTO batches(id,tenant_id,funding_source_id,folio,period_year,period_month,status,expected_total_cents,parent_batch_id,is_complementary,opening_balance_cents,statement_balance_cents) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		b.ID, b.TenantID, b.FundingSourceID, b.Folio, b.PeriodYear, b.PeriodMonth, b.Status, b.ExpectedTotalCents, b.ParentBatchID, b.IsComplementary, b.OpeningBalanceCents, b.StatementBalanceCents)
	return mapErr(err)
}
func (r ReconciliationRepo) ListBatches(ctx context.Context, tenantID string) ([]rec.Batch, error) {
	rows, err := r.Pool.Query(ctx, batchSelect+` WHERE b.tenant_id=$1 ORDER BY b.created_at DESC`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []rec.Batch{}
	for rows.Next() {
		b, err := scanBatch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *b)
	}
	return out, rows.Err()
}
func (r ReconciliationRepo) GetBatch(ctx context.Context, tenantID, id string) (*rec.Batch, error) {
	return scanBatch(r.Pool.QueryRow(ctx, batchSelect+` WHERE b.tenant_id=$1 AND b.id=$2`, tenantID, id))
}

// UpdateBatchStatus es condicional sobre el estado anterior: cerrar
// exige no-cerrado y reabrir exige cerrado, en el propio UPDATE. Doble
// cierre o cierre-vs-reapertura simultáneos: gana uno y el otro recibe
// conflicto en español, sin doble auditoría ni close_reason pisado.
func (r ReconciliationRepo) UpdateBatchStatus(ctx context.Context, tenantID, id, status, closeReason string) error {
	var q string
	switch status {
	case "cerrado":
		q = `UPDATE batches SET status='cerrado', close_reason=$4 WHERE tenant_id=$1 AND id=$2 AND status<>'cerrado'`
	case "abierto":
		q = `UPDATE batches SET status='abierto', close_reason=$4 WHERE tenant_id=$1 AND id=$2 AND status='cerrado'`
	default:
		return shared.Validation("estado de lote no válido")
	}
	ct, err := r.Pool.Exec(ctx, q, tenantID, id, status, closeReason)
	if err != nil {
		return mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		if _, gerr := r.GetBatch(ctx, tenantID, id); gerr == nil {
			if status == "cerrado" {
				return shared.Conflict("ese lote ya está cerrado")
			}
			return shared.Conflict("ese lote no está cerrado")
		}
		return shared.ErrNotFound
	}
	return nil
}

// CloseBatchTx cierra el lote fail-closed: periodo FOR SHARE y lote
// FOR UPDATE (orden periodo -> lote, igual que los guards 000020),
// recuento de pendientes y aprobaciones DENTRO de la tx, re-evaluación
// del servicio con esa foto (recount) y update condicional. Una subida
// en curso espera en el guard de lote o ya confirmó y entra en el
// recuento; nunca queda dentro de un lote cerrado sin contar.
func (r ReconciliationRepo) CloseBatchTx(ctx context.Context, tenantID, id, reason string, recount rec.BatchCloseRecount) (*rec.Batch, error) {
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout='15s'`); err != nil {
		return nil, mapErr(err)
	}
	var year, month int
	err = tx.QueryRow(ctx, `SELECT period_year,period_month FROM batches WHERE tenant_id=$1 AND id=$2`, tenantID, id).Scan(&year, &month)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, shared.ErrNotFound
	}
	if err != nil {
		return nil, mapErr(err)
	}
	var periodStatus string
	err = tx.QueryRow(ctx, `SELECT status FROM accounting_periods WHERE tenant_id=$1 AND period_year=$2 AND period_month=$3 FOR SHARE`, tenantID, year, month).Scan(&periodStatus)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, mapErr(err)
	}
	if periodStatus == rec.PeriodClosed {
		return nil, shared.Conflict("ese periodo de conciliación está cerrado; registra el ajuste extemporáneo en el periodo abierto o reabre el periodo con motivo y autorización del contador")
	}
	b, err := scanBatch(tx.QueryRow(ctx, batchSelect+` WHERE b.tenant_id=$1 AND b.id=$2 FOR UPDATE OF b`, tenantID, id))
	if err != nil {
		return nil, err
	}
	if b.Status == "cerrado" {
		return nil, shared.Conflict("ese lote ya está cerrado")
	}
	pd, pt, rd, err := batchPendingCounts(ctx, tx, tenantID, id)
	if err != nil {
		return nil, err
	}
	var approvalPending, extempPending int
	err = tx.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE status<>'duplicado' AND approval_status='pendiente'),
		count(*) FILTER (WHERE status<>'duplicado' AND approval_status='pendiente'
			AND (extemporaneous OR (issued_at IS NOT NULL
				AND (extract(year FROM issued_at)::int<>$3 OR extract(month FROM issued_at)::int<>$4))))
		FROM documents WHERE tenant_id=$1 AND batch_id=$2`, tenantID, id, year, month).Scan(&approvalPending, &extempPending)
	if err != nil {
		return nil, mapErr(err)
	}
	if err := recount(b, pd, pt, rd, approvalPending, extempPending); err != nil {
		return nil, err
	}
	ct, err := tx.Exec(ctx, `UPDATE batches SET status='cerrado', close_reason=$3
		WHERE tenant_id=$1 AND id=$2 AND status<>'cerrado'`, tenantID, id, reason)
	if err != nil {
		return nil, mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return nil, shared.Conflict("ese lote ya está cerrado")
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, mapErr(err)
	}
	return r.GetBatch(ctx, tenantID, id)
}
func (r ReconciliationRepo) NextFolioSeq(ctx context.Context, tenantID string, year, month int) (int, error) {
	var n int
	err := r.Pool.QueryRow(ctx, `SELECT count(*) FROM batches WHERE tenant_id=$1 AND period_year=$2 AND period_month=$3`, tenantID, year, month).Scan(&n)
	return n + 1, err
}
func (r ReconciliationRepo) BatchPendingCounts(ctx context.Context, tenantID, batchID string) (int, int, int, error) {
	return batchPendingCounts(ctx, r.Pool, tenantID, batchID)
}

func batchPendingCounts(ctx context.Context, q querier, tenantID, batchID string) (int, int, int, error) {
	var pd, pt, rd int
	err := q.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM documents d WHERE d.tenant_id=$1 AND d.batch_id=$2 AND d.status='validado' AND d.cfdi_status<>'cancelado' AND d.approval_status<>'rechazado' AND NOT (d.extemporaneous AND d.approval_status='pendiente')),
		(SELECT count(*) FROM bank_transactions WHERE tenant_id=$1 AND batch_id=$2 AND status='sin_conciliar'),
		(SELECT count(*) FROM documents WHERE tenant_id=$1 AND batch_id=$2 AND status='requiere_revision')`,
		tenantID, batchID).Scan(&pd, &pt, &rd)
	return pd, pt, rd, err
}

// ---- Documents ----
const docCols = `id,tenant_id,batch_id,kind,status,issuer_rfc,issuer_name,receiver_rfc,folio,cfdi_uuid,
issued_at,subtotal_cents,tax_cents,iva_cents,ieps_cents,discount_cents,total_cents,currency,category,description,
file_name,mime,size_bytes,sha256,storage_path,extraction_status,review_reason,duplicate_of,created_at,
COALESCE(created_by::text,''),payment_form,payment_method,cfdi_use,cfdi_status,has_payment_complement,missing_complement,
retention_isr_cents,retention_iva_cents,accounting_account,cost_center,deductible,deductible_reason,
creditable_iva_cents,non_creditable_iva_cents,pending_creditable_iva_cents,payment_complement_uuid,responsible_name,approval_status,requires_approval,
COALESCE(approver_id::text,''),approver_name,approved_at,approval_reason,sat_checked_at,COALESCE(sat_message,''),origin,spot_check_required,COALESCE(spot_checked_by::text,''),spot_checked_by_name,spot_checked_at,spot_check_verdict,extemporaneous,accounting_period_year,accounting_period_month,
COALESCE(funding_source_id::text,''),COALESCE((SELECT f.name FROM funding_sources f WHERE f.id=documents.funding_source_id AND f.tenant_id=documents.tenant_id),''),
COALESCE((SELECT f.type FROM funding_sources f WHERE f.id=documents.funding_source_id AND f.tenant_id=documents.tenant_id),''),
COALESCE((SELECT f.responsible_name FROM funding_sources f WHERE f.id=documents.funding_source_id AND f.tenant_id=documents.tenant_id),''),
cfdi_type,cfdi_relation_type,related_cfdi_uuids,extraction_provenance,extraction_raw_snapshot,
(SELECT count(*) FROM documents dup WHERE dup.tenant_id=documents.tenant_id AND dup.duplicate_of=documents.id AND dup.status='duplicado'),
cfdi_seal_status,cfdi_seal_message,efos_status,efos_message,efos_checked_at,
COALESCE((SELECT sum(m.allocated_cents) FROM matches m WHERE m.document_id=documents.id AND m.tenant_id=documents.tenant_id),0),
GREATEST(total_cents - COALESCE((SELECT sum(m.allocated_cents) FROM matches m WHERE m.document_id=documents.id AND m.tenant_id=documents.tenant_id),0),0)`

func scanDoc(row pgx.Row) (*rec.Document, error) {
	var d rec.Document
	var issued *time.Time
	var relatedUUIDs string
	err := row.Scan(&d.ID, &d.TenantID, &d.BatchID, &d.Kind, &d.Status, &d.IssuerRFC, &d.IssuerName,
		&d.ReceiverRFC, &d.Folio, &d.UUID, &issued, &d.SubtotalCents, &d.TaxCents, &d.IVACents, &d.IEPSCents, &d.DiscountCents,
		&d.TotalCents, &d.Currency, &d.Category, &d.Description, &d.FileName, &d.Mime, &d.SizeBytes,
		&d.SHA256, &d.StoragePath, &d.ExtractionStatus, &d.ReviewReason, &d.DuplicateOf, &d.CreatedAt,
		&d.CreatedBy, &d.PaymentForm, &d.PaymentMethod, &d.CFDIUse, &d.CFDIStatus, &d.HasPaymentComplement, &d.MissingComplement,
		&d.RetentionISRCents, &d.RetentionIVACents, &d.AccountingAccount, &d.CostCenter, &d.Deductible, &d.DeductibleReason,
		&d.CreditableIVACents, &d.NonCreditableIVACents, &d.PendingCreditableIVACents, &d.PaymentComplementUUID, &d.ResponsibleName, &d.ApprovalStatus, &d.RequiresApproval,
		&d.ApproverID, &d.ApproverName, &d.ApprovedAt, &d.ApprovalReason, &d.SATCheckedAt, &d.SATMessage, &d.Origin, &d.SpotCheckRequired, &d.SpotCheckedBy, &d.SpotCheckedByName, &d.SpotCheckedAt, &d.SpotCheckVerdict, &d.Extemporaneous, &d.AccountingPeriodYear, &d.AccountingPeriodMonth, &d.FundingSourceID, &d.FundingSourceName, &d.FundingType, &d.FundingResponsibleName, &d.CFDIType, &d.CFDIRelationType, &relatedUUIDs, &d.ExtractionProvenance, &d.ExtractionRawSnapshot, &d.DuplicateCount, &d.CFDISealStatus, &d.CFDISealMessage, &d.EFOSStatus, &d.EFOSMessage, &d.EFOSCheckedAt, &d.MatchedCents, &d.RemainingCents)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, shared.ErrNotFound
	}
	if err != nil {
		return nil, mapErr(err)
	}
	if issued != nil {
		s := issued.Format("2006-01-02")
		d.IssuedAt = &s
	}
	for _, u := range strings.Split(relatedUUIDs, ",") {
		if u = strings.ToUpper(strings.TrimSpace(u)); u != "" {
			d.RelatedUUIDs = append(d.RelatedUUIDs, u)
		}
	}
	d.HasOriginal = d.StoragePath != ""
	// Lectura con verdad de servidor: desglose IVA/IEPS e IVA acreditable
	// recalculados aunque el dato guardado sea viejo (PPD acreditado,
	// cancelado acreditado, IEPS dentro del IVA). No escribe nada.
	d.CFDIStatus = rec.NormalizeCFDIStatus(d.CFDIStatus, d.UUID)
	d.ApplyServerTaxRules()
	return &d, nil
}
func dateArg(s *string) any {
	if s == nil || *s == "" {
		return nil
	}
	return *s
}
func uuidArg(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// prepareDocumentForWrite es la última línea de servidor antes de guardar:
// UUID normalizado (el índice único es por lower(cfdi_uuid)), estado SAT
// persistible e IVA acreditable recalculado. Lo que mande el cliente en
// creditable/non_creditable/pending se ignora siempre.
func prepareDocumentForWrite(d *rec.Document) {
	d.UUID = strings.ToUpper(strings.TrimSpace(d.UUID))
	d.PaymentComplementUUID = strings.ToUpper(strings.TrimSpace(d.PaymentComplementUUID))
	if d.PaymentComplementUUID != "" {
		d.HasPaymentComplement = true
	}
	d.CFDIStatus = rec.NormalizeCFDIStatus(d.CFDIStatus, d.UUID)
	if d.CFDIStatus == "" {
		if d.UUID != "" {
			d.CFDIStatus = rec.CFDIStatusDesconocido
		} else {
			d.CFDIStatus = rec.CFDIStatusNoAplica
		}
	}
	d.CFDIType = strings.ToUpper(strings.TrimSpace(d.CFDIType))
	switch d.CFDIType {
	case "", "I", "E", "P", "N", "T":
	default:
		d.ReviewReason = strings.TrimSpace(d.ReviewReason + " Tipo de CFDI no reconocido (" + d.CFDIType + "): queda en revisión contra el XML.")
		d.CFDIType = ""
		d.Status = "requiere_revision"
	}
	d.CFDIRelationType = strings.TrimSpace(d.CFDIRelationType)
	seen := map[string]bool{}
	related := d.RelatedUUIDs[:0]
	for _, u := range d.RelatedUUIDs {
		if u = strings.ToUpper(strings.TrimSpace(u)); u != "" && !seen[u] {
			seen[u] = true
			related = append(related, u)
		}
	}
	d.RelatedUUIDs = related
	d.ExtractionProvenance = strings.TrimSpace(d.ExtractionProvenance)
	d.CFDISealStatus = rec.NormalizeSealStatus(d.CFDISealStatus)
	if d.Kind != "cfdi" && d.UUID == "" && d.CFDISealStatus == rec.SealSinVerificar {
		d.CFDISealStatus = rec.SealNoAplica
	}
	d.EFOSStatus = rec.NormalizeEFOSStatus(d.EFOSStatus)
	d.ApplyServerTaxRules()
}

func relatedUUIDsArg(d *rec.Document) string { return strings.Join(d.RelatedUUIDs, ",") }

func (r ReconciliationRepo) CreateDocument(ctx context.Context, d *rec.Document) error {
	prepareDocumentForWrite(d)
	ct, err := r.Pool.Exec(ctx, `INSERT INTO documents(id,tenant_id,batch_id,kind,status,issuer_rfc,issuer_name,receiver_rfc,folio,cfdi_uuid,issued_at,subtotal_cents,tax_cents,iva_cents,ieps_cents,discount_cents,total_cents,currency,category,description,file_name,mime,size_bytes,sha256,storage_path,extraction_status,review_reason,duplicate_of,created_by,payment_form,payment_method,cfdi_use,cfdi_status,has_payment_complement,missing_complement,retention_isr_cents,retention_iva_cents,accounting_account,cost_center,deductible,deductible_reason,creditable_iva_cents,non_creditable_iva_cents,pending_creditable_iva_cents,payment_complement_uuid,responsible_name,approval_status,requires_approval,approver_id,approver_name,approved_at,approval_reason,sat_checked_at,sat_message,origin,spot_check_required,spot_checked_by,spot_checked_by_name,spot_checked_at,spot_check_verdict,extemporaneous,accounting_period_year,accounting_period_month,funding_source_id,cfdi_type,cfdi_relation_type,related_cfdi_uuids,extraction_provenance,extraction_raw_snapshot,cfdi_seal_status,cfdi_seal_message,efos_status,efos_message,efos_checked_at)
	VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31,$32,$33,$34,$35,$36,$37,$38,$39,$40,$41,$42,$43,$44,$45,$46,$47,$48,$49,$50,$51,$52,$53,$54,$55,$56,$57,$58,$59,$60,$61,$62,$63,$64,$65,$66,$67,$68,$69,$70,$71,$72,$73,$74) ON CONFLICT DO NOTHING`,
		d.ID, d.TenantID, d.BatchID, d.Kind, d.Status, d.IssuerRFC, d.IssuerName, d.ReceiverRFC, d.Folio, d.UUID,
		dateArg(d.IssuedAt), d.SubtotalCents, d.TaxCents, d.IVACents, d.IEPSCents, d.DiscountCents, d.TotalCents, d.Currency, d.Category,
		d.Description, d.FileName, d.Mime, d.SizeBytes, d.SHA256, d.StoragePath, d.ExtractionStatus, d.ReviewReason, d.DuplicateOf,
		uuidArg(d.CreatedBy), d.PaymentForm, d.PaymentMethod, d.CFDIUse, d.CFDIStatus, d.HasPaymentComplement, d.MissingComplement,
		d.RetentionISRCents, d.RetentionIVACents, d.AccountingAccount, d.CostCenter, d.Deductible, d.DeductibleReason,
		d.CreditableIVACents, d.NonCreditableIVACents, d.PendingCreditableIVACents, d.PaymentComplementUUID, d.ResponsibleName, d.ApprovalStatus, d.RequiresApproval,
		uuidArg(d.ApproverID), d.ApproverName, d.ApprovedAt, d.ApprovalReason, d.SATCheckedAt, d.SATMessage, d.Origin, d.SpotCheckRequired, uuidArg(d.SpotCheckedBy), d.SpotCheckedByName, d.SpotCheckedAt, d.SpotCheckVerdict, d.Extemporaneous, d.AccountingPeriodYear, d.AccountingPeriodMonth, uuidArg(d.FundingSourceID), d.CFDIType, d.CFDIRelationType, relatedUUIDsArg(d), d.ExtractionProvenance, d.ExtractionRawSnapshot, d.CFDISealStatus, d.CFDISealMessage, d.EFOSStatus, d.EFOSMessage, d.EFOSCheckedAt)
	if err != nil {
		return mapErr(err)
	}
	if ct.RowsAffected() > 0 {
		return nil
	}
	// ON CONFLICT DO NOTHING sin fila: o es reintento idempotente del mismo
	// id en la misma empresa (éxito, no duplicar), o el UUID de CFDI ya
	// tiene un original no duplicado (índice único 000018). El duplicado
	// visible sí se puede guardar: el índice excluye status='duplicado'.
	if existing, err := r.GetDocument(ctx, d.TenantID, d.ID); err == nil && existing != nil {
		return nil
	}
	if d.UUID != "" && d.Status != "duplicado" {
		if existing, err := r.FindDocumentByCFDIUUID(ctx, d.TenantID, d.UUID); err == nil && existing != nil {
			return fmt.Errorf("%w: %s", rec.ErrDuplicateCFDIUUID, existing.ID)
		}
	}
	return shared.Conflict("el comprobante ya existe; recarga y revisa si es duplicado")
}
func (r ReconciliationRepo) GetDocument(ctx context.Context, tenantID, id string) (*rec.Document, error) {
	return scanDoc(r.Pool.QueryRow(ctx, `SELECT `+docCols+` FROM documents WHERE tenant_id=$1 AND id=$2`, tenantID, id))
}

// FindDocumentByCFDIUUID devuelve el original no duplicado con ese UUID
// en la empresa (el que protege el índice único), o ErrNotFound.
func (r ReconciliationRepo) FindDocumentByCFDIUUID(ctx context.Context, tenantID, uuid string) (*rec.Document, error) {
	return scanDoc(r.Pool.QueryRow(ctx, `SELECT `+docCols+` FROM documents
		WHERE tenant_id=$1 AND cfdi_uuid<>'' AND lower(cfdi_uuid)=lower($2) AND status<>'duplicado'
		ORDER BY created_at, id LIMIT 1`, tenantID, strings.TrimSpace(uuid)))
}
func (r ReconciliationRepo) ListDocuments(ctx context.Context, tenantID, batchID, status, q string) ([]rec.Document, error) {
	query := `SELECT ` + docCols + ` FROM documents WHERE tenant_id=$1`
	args := []any{tenantID}
	if batchID != "" {
		args = append(args, batchID)
		query += fmt.Sprintf(` AND batch_id=$%d`, len(args))
	}
	if status != "" {
		args = append(args, status)
		query += fmt.Sprintf(` AND status=$%d`, len(args))
	}
	if q != "" {
		esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q)
		args = append(args, "%"+esc+"%")
		query += fmt.Sprintf(` AND (issuer_name ILIKE $%d OR issuer_rfc ILIKE $%d OR folio ILIKE $%d OR description ILIKE $%d OR file_name ILIKE $%d)`, len(args), len(args), len(args), len(args), len(args))
	}
	query += ` ORDER BY created_at ASC, id ASC LIMIT 1000`
	rows, err := r.Pool.Query(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []rec.Document{}
	for rows.Next() {
		d, err := scanDoc(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}
func (r ReconciliationRepo) UpdateDocument(ctx context.Context, d *rec.Document) error {
	return r.updateDocument(ctx, d, "", "", 0, false)
}

// UpdateDocumentIfUnchanged: concurrencia optimista para aprobar/editar.
// Solo escribe si estado, estado de aprobación y total siguen como los
// leyó quien decide; si otra persona lo tocó en medio, conflicto en
// español y nadie pisa la decisión ajena en silencio.
func (r ReconciliationRepo) UpdateDocumentIfUnchanged(ctx context.Context, d *rec.Document, expectedStatus, expectedApprovalStatus string, expectedTotalCents int64) error {
	return r.updateDocument(ctx, d, expectedStatus, expectedApprovalStatus, expectedTotalCents, true)
}

func (r ReconciliationRepo) updateDocument(ctx context.Context, d *rec.Document, expectedStatus, expectedApprovalStatus string, expectedTotalCents int64, conditional bool) error {
	prepareDocumentForWrite(d)
	query := `UPDATE documents SET kind=$3,status=$4,issuer_rfc=$5,issuer_name=$6,receiver_rfc=$7,folio=$8,cfdi_uuid=$9,issued_at=$10,subtotal_cents=$11,tax_cents=$12,iva_cents=$13,ieps_cents=$14,discount_cents=$15,total_cents=$16,currency=$17,category=$18,description=$19,extraction_status=$20,review_reason=$21,duplicate_of=$22,payment_form=$23,payment_method=$24,cfdi_use=$25,cfdi_status=$26,has_payment_complement=$27,missing_complement=$28,retention_isr_cents=$29,retention_iva_cents=$30,accounting_account=$31,cost_center=$32,deductible=$33,deductible_reason=$34,creditable_iva_cents=$35,non_creditable_iva_cents=$36,pending_creditable_iva_cents=$37,payment_complement_uuid=$38,responsible_name=$39,approval_status=$40,requires_approval=$41,approver_id=$42,approver_name=$43,approved_at=$44,approval_reason=$45,sat_checked_at=$46,sat_message=$47,origin=$48,spot_check_required=$49,spot_checked_by=$50,spot_checked_by_name=$51,spot_checked_at=$52,spot_check_verdict=$53,extemporaneous=$54,accounting_period_year=$55,accounting_period_month=$56,funding_source_id=$57,cfdi_type=$58,cfdi_relation_type=$59,related_cfdi_uuids=$60,extraction_provenance=$61,extraction_raw_snapshot=$62,cfdi_seal_status=$63,cfdi_seal_message=$64,efos_status=$65,efos_message=$66,efos_checked_at=$67 WHERE tenant_id=$1 AND id=$2`
	args := []any{d.TenantID, d.ID, d.Kind, d.Status, d.IssuerRFC, d.IssuerName, d.ReceiverRFC, d.Folio, d.UUID, dateArg(d.IssuedAt),
		d.SubtotalCents, d.TaxCents, d.IVACents, d.IEPSCents, d.DiscountCents, d.TotalCents, d.Currency, d.Category, d.Description,
		d.ExtractionStatus, d.ReviewReason, d.DuplicateOf, d.PaymentForm, d.PaymentMethod, d.CFDIUse, d.CFDIStatus,
		d.HasPaymentComplement, d.MissingComplement, d.RetentionISRCents, d.RetentionIVACents, d.AccountingAccount,
		d.CostCenter, d.Deductible, d.DeductibleReason, d.CreditableIVACents, d.NonCreditableIVACents, d.PendingCreditableIVACents, d.PaymentComplementUUID,
		d.ResponsibleName, d.ApprovalStatus, d.RequiresApproval, uuidArg(d.ApproverID), d.ApproverName, d.ApprovedAt, d.ApprovalReason, d.SATCheckedAt, d.SATMessage, d.Origin, d.SpotCheckRequired, uuidArg(d.SpotCheckedBy), d.SpotCheckedByName, d.SpotCheckedAt, d.SpotCheckVerdict, d.Extemporaneous, d.AccountingPeriodYear, d.AccountingPeriodMonth, uuidArg(d.FundingSourceID), d.CFDIType, d.CFDIRelationType, relatedUUIDsArg(d), d.ExtractionProvenance, d.ExtractionRawSnapshot, d.CFDISealStatus, d.CFDISealMessage, d.EFOSStatus, d.EFOSMessage, d.EFOSCheckedAt}
	if conditional {
		query += ` AND status=$68 AND approval_status=$69 AND total_cents=$70`
		args = append(args, expectedStatus, expectedApprovalStatus, expectedTotalCents)
	}
	ct, err := r.Pool.Exec(ctx, query, args...)
	if err != nil {
		if strings.Contains(err.Error(), "idx_documents_cfdi_uuid_unique") {
			return fmt.Errorf("%w: %s", rec.ErrDuplicateCFDIUUID, d.UUID)
		}
		return mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		if conditional {
			if _, err := r.GetDocument(ctx, d.TenantID, d.ID); err == nil {
				return shared.Conflict("el comprobante cambió mientras lo editabas o decidías; recarga la pantalla y revisa el dato actual antes de guardar")
			}
		}
		return shared.ErrNotFound
	}
	return nil
}

// ListDocumentsForExport / ListMatchesForExport / ListTransactionsForExport:
// sin LIMIT, para que la exportación nunca trunque en silencio. Las listas
// de pantalla conservan su tope/paginación aparte.
func (r ReconciliationRepo) ListDocumentsForExport(ctx context.Context, tenantID, batchID string) ([]rec.Document, error) {
	query := `SELECT ` + docCols + ` FROM documents WHERE tenant_id=$1`
	args := []any{tenantID}
	if batchID != "" {
		args = append(args, batchID)
		query += fmt.Sprintf(` AND batch_id=$%d`, len(args))
	}
	query += ` ORDER BY created_at ASC, id ASC`
	rows, err := r.Pool.Query(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []rec.Document{}
	for rows.Next() {
		d, err := scanDoc(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}
func (r ReconciliationRepo) ListMatchesForExport(ctx context.Context, tenantID, batchID string) ([]rec.Match, error) {
	q := matchSelect + ` WHERE m.tenant_id=$1`
	args := []any{tenantID}
	if batchID != "" {
		args = append(args, batchID)
		q += ` AND m.batch_id=$2`
	}
	q += ` ORDER BY m.created_at DESC, m.id`
	rows, err := r.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []rec.Match{}
	for rows.Next() {
		m, err := scanMatch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}
func (r ReconciliationRepo) ListTransactionsForExport(ctx context.Context, tenantID, batchID, status string) ([]rec.BankTransaction, error) {
	q := txnSelect + ` WHERE t.tenant_id=$1`
	args := []any{tenantID}
	if batchID != "" {
		args = append(args, batchID)
		q += fmt.Sprintf(` AND t.batch_id=$%d`, len(args))
	}
	if status != "" {
		args = append(args, status)
		q += fmt.Sprintf(` AND t.status=$%d`, len(args))
	}
	q += ` ORDER BY COALESCE(s.created_at, t.created_at), COALESCE(t.statement_seq, 2147483647), t.seq`
	rows, err := r.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []rec.BankTransaction{}
	for rows.Next() {
		t, err := scanTxn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// FindDuplicateContent busca, dentro del mismo tenant, un comprobante ya
// registrado que sea el mismo que d. El servicio lo marca duplicado (fuera
// de totales, pero visible con su referencia).
//
// Orden de las reglas:
//  1. UUID manda: mismo cfdi_uuid es el mismo CFDI aunque difieran total,
//     fecha o RFC (una lectura distinta del mismo XML no es otro gasto).
//     Con UUID presente no se cae a folio: otro UUID es otro CFDI.
//  2. Folio: mismo emisor (RFC) + folio + total + fecha.
//  3. Ticket sin folio ni UUID: mismo issuer_name normalizado + total +
//     fecha, solo si el nombre no viene vacío y el total es > 0. Ojo: dos
//     compras legítimas al mismo proveedor, mismo total y mismo día caen
//     aquí; por eso queda visible como duplicado y no se borra nada, para
//     que una persona lo revise contra el original.
//
// Un comprobante ya aprobado como no duplicado contra ese original no se
// vuelve a marcar (duplicate_reviews aprobada); contra otro original sí.
func (r ReconciliationRepo) FindDuplicateContent(ctx context.Context, d *rec.Document) (*rec.Document, error) {
	if strings.TrimSpace(d.UUID) != "" {
		return scanDoc(r.Pool.QueryRow(ctx, `SELECT `+docCols+` FROM documents
			WHERE tenant_id=$1 AND id<>$2 AND status<>'duplicado' AND NOT EXISTS (SELECT 1 FROM duplicate_reviews dr WHERE dr.tenant_id=$1 AND dr.document_id=$2 AND dr.original_document_id=documents.id AND dr.status='aprobado')
			AND cfdi_uuid<>'' AND lower(cfdi_uuid)=lower($3)
			ORDER BY created_at, id LIMIT 1`,
			d.TenantID, d.ID, strings.TrimSpace(d.UUID)))
	}
	if d.IssuedAt == nil || *d.IssuedAt == "" || d.TotalCents <= 0 {
		return nil, shared.ErrNotFound
	}
	if strings.TrimSpace(d.Folio) != "" {
		if d.IssuerRFC == "" {
			return nil, shared.ErrNotFound
		}
		return scanDoc(r.Pool.QueryRow(ctx, `SELECT `+docCols+` FROM documents
			WHERE tenant_id=$1 AND id<>$2 AND status<>'duplicado' AND NOT EXISTS (SELECT 1 FROM duplicate_reviews dr WHERE dr.tenant_id=$1 AND dr.document_id=$2 AND dr.original_document_id=documents.id AND dr.status='aprobado') AND issuer_rfc=$3
			AND folio=$4 AND total_cents=$5 AND issued_at=$6
			ORDER BY created_at, id LIMIT 1`,
			d.TenantID, d.ID, d.IssuerRFC, d.Folio, d.TotalCents, *d.IssuedAt))
	}
	if strings.TrimSpace(d.IssuerName) == "" {
		return nil, shared.ErrNotFound
	}
	return scanDoc(r.Pool.QueryRow(ctx, `SELECT `+docCols+` FROM documents
		WHERE tenant_id=$1 AND id<>$2 AND status<>'duplicado' AND NOT EXISTS (SELECT 1 FROM duplicate_reviews dr WHERE dr.tenant_id=$1 AND dr.document_id=$2 AND dr.original_document_id=documents.id AND dr.status='aprobado')
		AND folio='' AND cfdi_uuid=''
		AND lower(regexp_replace(trim(issuer_name), '\s+', ' ', 'g'))
		  = lower(regexp_replace(trim($3), '\s+', ' ', 'g'))
		AND total_cents=$4 AND issued_at=$5
		AND (issuer_rfc='' OR $6='' OR issuer_rfc=$6)
		ORDER BY created_at, id LIMIT 1`,
		d.TenantID, d.ID, d.IssuerName, d.TotalCents, *d.IssuedAt, d.IssuerRFC))
}

// CreateFinding persiste un hallazgo en document_findings (migración
// 000010). Queda preparado y acotado: hoy los hallazgos de la API se
// calculan al responder (EvaluateFindings) y nadie llama esto todavía;
// no se afirma persistencia hasta cablearlo en ingestion.
func (r ReconciliationRepo) CreateFinding(ctx context.Context, tenantID, documentID, batchID string, f rec.Finding) error {
	_, err := r.Pool.Exec(ctx, `INSERT INTO document_findings(id,tenant_id,document_id,batch_id,code,severity,status,detail)
		VALUES($1,$2,$3,$4,$5,$6,'abierto',$7)`,
		security.NewID(), tenantID, documentID, uuidArg(batchID), f.Code, f.Severity, f.Message)
	return mapErr(err)
}
func (r ReconciliationRepo) FindBySHA256(ctx context.Context, tenantID, sha string) (*rec.Document, error) {
	return scanDoc(r.Pool.QueryRow(ctx, `SELECT `+docCols+` FROM documents WHERE tenant_id=$1 AND sha256=$2`, tenantID, sha))
}

// ---- Transactions ----
const txnSelect = `SELECT t.id,t.tenant_id,t.batch_id,t.txn_date,t.description,t.reference,t.amount_cents,t.balance_cents,t.status,
COALESCE((SELECT sum(m.allocated_cents) FROM matches m JOIN documents d ON d.id=m.document_id WHERE m.bank_transaction_id=t.id AND m.tenant_id=t.tenant_id AND d.tenant_id=t.tenant_id AND d.cfdi_status<>'cancelado'),0),t.row_hash,t.created_at,COALESCE(t.statement_id::text,''),t.seq,COALESCE(t.statement_seq,0) FROM bank_transactions t LEFT JOIN bank_statements s ON s.id=t.statement_id AND s.tenant_id=t.tenant_id`

func scanTxn(row pgx.Row) (*rec.BankTransaction, error) {
	var t rec.BankTransaction
	var date time.Time
	err := row.Scan(&t.ID, &t.TenantID, &t.BatchID, &date, &t.Description, &t.Reference, &t.AmountCents, &t.BalanceCents, &t.Status, &t.MatchedCents, &t.RowHash, &t.CreatedAt, &t.StatementID, &t.Seq, &t.StatementSeq)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, shared.ErrNotFound
	}
	t.TxnDate = date.Format("2006-01-02")
	return &t, mapErr(err)
}
func (r ReconciliationRepo) CreateTransaction(ctx context.Context, t *rec.BankTransaction) error {
	_, err := r.Pool.Exec(ctx, `INSERT INTO bank_transactions(id,tenant_id,batch_id,txn_date,description,reference,amount_cents,balance_cents,status,row_hash,statement_id,statement_seq) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,NULLIF($12,0))`,
		t.ID, t.TenantID, t.BatchID, t.TxnDate, t.Description, t.Reference, t.AmountCents, t.BalanceCents, t.Status, t.RowHash, uuidArg(t.StatementID), t.StatementSeq)
	return mapErr(err)
}
func (r ReconciliationRepo) GetTransaction(ctx context.Context, tenantID, id string) (*rec.BankTransaction, error) {
	return scanTxn(r.Pool.QueryRow(ctx, txnSelect+` WHERE t.tenant_id=$1 AND t.id=$2`, tenantID, id))
}
func (r ReconciliationRepo) ListTransactions(ctx context.Context, tenantID, batchID, status string) ([]rec.BankTransaction, error) {
	q := txnSelect + ` WHERE t.tenant_id=$1`
	args := []any{tenantID}
	if batchID != "" {
		args = append(args, batchID)
		q += fmt.Sprintf(` AND t.batch_id=$%d`, len(args))
	}
	if status != "" {
		args = append(args, status)
		q += fmt.Sprintf(` AND t.status=$%d`, len(args))
	}
	// Orden del documento: primero el estado de cuenta en el orden en que
	// se subió, dentro de él la posición exacta en el documento
	// (statement_seq); lo manual/sin documento, por orden de captura (seq).
	q += ` ORDER BY COALESCE(s.created_at, t.created_at), COALESCE(t.statement_seq, 2147483647), t.seq LIMIT 2000`
	rows, err := r.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []rec.BankTransaction{}
	for rows.Next() {
		t, err := scanTxn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}
func (r ReconciliationRepo) UpdateTransactionStatus(ctx context.Context, tenantID, id, status string) error {
	ct, err := r.Pool.Exec(ctx, `UPDATE bank_transactions SET status=$3 WHERE tenant_id=$1 AND id=$2`, tenantID, id, status)
	if err == nil && ct.RowsAffected() == 0 {
		return shared.ErrNotFound
	}
	return mapErr(err)
}
func (r ReconciliationRepo) TransactionRowExists(ctx context.Context, tenantID, batchID, rowHash string) (bool, error) {
	var ok bool
	err := r.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM bank_transactions WHERE tenant_id=$1 AND batch_id=$2 AND row_hash=$3)`, tenantID, batchID, rowHash).Scan(&ok)
	return ok, mapErr(err)
}

// LinkTransactionStatement liga un movimiento ya importado (duplicado al
// reimportar) a su documento y a su posición exacta en él, para que el
// listado siga el orden del estado de cuenta sin borrar ni duplicar nada.
// La posición se actualiza siempre que sea este mismo documento (o aún
// no tenga documento): si una mejora del lector hace visible un renglón
// antes omitido, los duplicados se recorren a su nuevo # en vez de
// quedarse con la posición vieja y salir fuera de orden o repetidos.
// No roba movimientos ligados a otro documento.
func (r ReconciliationRepo) LinkTransactionStatement(ctx context.Context, tenantID, batchID, rowHash, statementID string, statementSeq int) error {
	_, err := r.Pool.Exec(ctx, `UPDATE bank_transactions
		SET statement_id=$4,
		    statement_seq=NULLIF($5,0)
		WHERE tenant_id=$1 AND batch_id=$2 AND row_hash=$3
		  AND (statement_id IS NULL OR statement_id=$4)`,
		tenantID, batchID, rowHash, uuidArg(statementID), statementSeq)
	return mapErr(err)
}

// RefreshTransactionFromStatement actualiza concepto, referencia y hash
// de un movimiento ya ligado a este documento cuando se reimporta el
// mismo archivo y el lector separó mejor concepto y detalle. No toca
// monto, fecha, saldo ni conciliaciones; un movimiento ya conciliado
// conserva su estado.
func (r ReconciliationRepo) RefreshTransactionFromStatement(ctx context.Context, tenantID, statementID, txnID, description, reference, rowHash, status string) error {
	_, err := r.Pool.Exec(ctx, `UPDATE bank_transactions
		SET description=$4, reference=$5, row_hash=$6,
		    status=CASE WHEN status='conciliado' THEN status ELSE $7 END
		WHERE tenant_id=$1 AND statement_id=$2 AND id=$3`,
		tenantID, uuidArg(statementID), uuidArg(txnID), description, reference, rowHash, status)
	return mapErr(err)
}

// ---- Estados de cuenta en custodia (documento original) ----
const stmtCols = `s.id,s.tenant_id,s.batch_id,s.file_name,s.mime,s.size_bytes,s.sha256,s.storage_path,s.status,
s.parsed_count,s.imported_count,s.duplicates_count,s.errors_count,s.credits_cents,s.debits_cents,s.net_cents,
s.opening_balance_cents,s.closing_balance_cents,s.balance_difference_cents,
COALESCE(s.first_txn_date::text,''),COALESCE(s.last_txn_date::text,''),
COALESCE(s.created_by::text,''),s.created_by_name,s.created_at,
(SELECT count(*) FROM bank_transactions t WHERE t.statement_id=s.id AND t.tenant_id=s.tenant_id),
COALESCE((SELECT sum(t.amount_cents) FROM bank_transactions t WHERE t.statement_id=s.id AND t.tenant_id=s.tenant_id AND t.amount_cents>0),0),
COALESCE((SELECT sum(-t.amount_cents) FROM bank_transactions t WHERE t.statement_id=s.id AND t.tenant_id=s.tenant_id AND t.amount_cents<0),0),
COALESCE((SELECT sum(t.amount_cents) FROM bank_transactions t WHERE t.statement_id=s.id AND t.tenant_id=s.tenant_id),0)`

func scanStatement(row pgx.Row) (*rec.BankStatement, error) {
	var st rec.BankStatement
	err := row.Scan(&st.ID, &st.TenantID, &st.BatchID, &st.FileName, &st.Mime, &st.SizeBytes, &st.SHA256, &st.StoragePath, &st.Status,
		&st.ParsedCount, &st.ImportedCount, &st.DuplicatesCount, &st.ErrorsCount, &st.CreditsCents, &st.DebitsCents, &st.NetCents,
		&st.OpeningBalanceCents, &st.ClosingBalanceCents, &st.BalanceDifferenceCents,
		&st.FirstTxnDate, &st.LastTxnDate, &st.CreatedBy, &st.CreatedByName, &st.CreatedAt,
		&st.LinkedCount, &st.LinkedCreditsCents, &st.LinkedDebitsCents, &st.LinkedNetCents)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, shared.ErrNotFound
	}
	return &st, mapErr(err)
}
func dateArgStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}
func (r ReconciliationRepo) CreateBankStatement(ctx context.Context, st *rec.BankStatement) error {
	_, err := r.Pool.Exec(ctx, `INSERT INTO bank_statements(id,tenant_id,batch_id,file_name,mime,size_bytes,sha256,storage_path,status,created_by,created_by_name)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		st.ID, st.TenantID, st.BatchID, st.FileName, st.Mime, st.SizeBytes, st.SHA256, st.StoragePath, st.Status, uuidArg(st.CreatedBy), st.CreatedByName)
	return mapErr(err)
}
func (r ReconciliationRepo) UpdateBankStatementImport(ctx context.Context, st *rec.BankStatement) error {
	ct, err := r.Pool.Exec(ctx, `UPDATE bank_statements SET status=$3,parsed_count=$4,imported_count=$5,duplicates_count=$6,errors_count=$7,
		credits_cents=$8,debits_cents=$9,net_cents=$10,opening_balance_cents=$11,closing_balance_cents=$12,balance_difference_cents=$13,
		first_txn_date=$14,last_txn_date=$15 WHERE tenant_id=$1 AND id=$2`,
		st.TenantID, st.ID, st.Status, st.ParsedCount, st.ImportedCount, st.DuplicatesCount, st.ErrorsCount,
		st.CreditsCents, st.DebitsCents, st.NetCents, st.OpeningBalanceCents, st.ClosingBalanceCents, st.BalanceDifferenceCents,
		dateArgStr(st.FirstTxnDate), dateArgStr(st.LastTxnDate))
	if err == nil && ct.RowsAffected() == 0 {
		return shared.ErrNotFound
	}
	return mapErr(err)
}
func (r ReconciliationRepo) FindBankStatementBySHA(ctx context.Context, tenantID, batchID, sha string) (*rec.BankStatement, error) {
	return scanStatement(r.Pool.QueryRow(ctx, `SELECT `+stmtCols+` FROM bank_statements s WHERE s.tenant_id=$1 AND s.batch_id=$2 AND s.sha256=$3`, tenantID, batchID, sha))
}
func (r ReconciliationRepo) GetBankStatement(ctx context.Context, tenantID, id string) (*rec.BankStatement, error) {
	return scanStatement(r.Pool.QueryRow(ctx, `SELECT `+stmtCols+` FROM bank_statements s WHERE s.tenant_id=$1 AND s.id=$2`, tenantID, id))
}

// ListBankStatementsForExport: sin el LIMIT 100 de pantalla, para que el
// paquete de salida no deje estados de cuenta fuera en silencio.
func (r ReconciliationRepo) ListBankStatementsForExport(ctx context.Context, tenantID, batchID string) ([]rec.BankStatement, error) {
	rows, err := r.Pool.Query(ctx, `SELECT `+stmtCols+` FROM bank_statements s WHERE s.tenant_id=$1 AND s.batch_id=$2 ORDER BY s.created_at ASC, s.id ASC`, tenantID, batchID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []rec.BankStatement{}
	for rows.Next() {
		st, err := scanStatement(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *st)
	}
	return out, rows.Err()
}
func (r ReconciliationRepo) ListBankStatements(ctx context.Context, tenantID, batchID string) ([]rec.BankStatement, error) {
	rows, err := r.Pool.Query(ctx, `SELECT `+stmtCols+` FROM bank_statements s WHERE s.tenant_id=$1 AND s.batch_id=$2 ORDER BY s.created_at DESC LIMIT 100`, tenantID, batchID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []rec.BankStatement{}
	for rows.Next() {
		st, err := scanStatement(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *st)
	}
	return out, rows.Err()
}

// ListBankStatementTransactions trae TODOS los movimientos de un estado de
// cuenta en custodia, sin LIMIT ni paginación, en el orden exacto del
// documento (statement_seq; desempate por seq de captura). La comparación
// lado a lado depende de esto: ningún movimiento ligado puede quedar fuera
// por un tope de lista. Tenant siempre en el WHERE.
func (r ReconciliationRepo) ListBankStatementTransactions(ctx context.Context, tenantID, statementID string) ([]rec.BankTransaction, error) {
	rows, err := r.Pool.Query(ctx, txnSelect+` WHERE t.tenant_id=$1 AND t.statement_id=$2
		ORDER BY COALESCE(t.statement_seq, 2147483647), t.seq`, tenantID, uuidArg(statementID))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []rec.BankTransaction{}
	for rows.Next() {
		t, err := scanTxn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// ---- Matches ----
const matchSelect = `SELECT m.id,m.tenant_id,m.batch_id,m.document_id,m.bank_transaction_id,m.kind,m.score,m.explanation,m.allocated_cents,d.total_cents,t.description,m.created_at
FROM matches m JOIN documents d ON d.id=m.document_id AND d.tenant_id=m.tenant_id JOIN bank_transactions t ON t.id=m.bank_transaction_id AND t.tenant_id=m.tenant_id`

func scanMatch(row pgx.Row) (*rec.Match, error) {
	var m rec.Match
	err := row.Scan(&m.ID, &m.TenantID, &m.BatchID, &m.DocumentID, &m.BankTransactionID, &m.Kind, &m.Score, &m.Explanation, &m.AllocatedCents, &m.DocumentTotalCents, &m.BankDescription, &m.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, shared.ErrNotFound
	}
	return &m, mapErr(err)
}
func (r ReconciliationRepo) ListMatches(ctx context.Context, tenantID, batchID string) ([]rec.Match, error) {
	q := matchSelect + ` WHERE m.tenant_id=$1`
	args := []any{tenantID}
	if batchID != "" {
		args = append(args, batchID)
		q += ` AND m.batch_id=$2`
	}
	q += ` ORDER BY m.created_at DESC LIMIT 2000`
	rows, err := r.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []rec.Match{}
	for rows.Next() {
		m, err := scanMatch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}
func (r ReconciliationRepo) GetMatch(ctx context.Context, tenantID, id string) (*rec.Match, error) {
	return scanMatch(r.Pool.QueryRow(ctx, matchSelect+` WHERE m.tenant_id=$1 AND m.id=$2`, tenantID, id))
}
func (r ReconciliationRepo) DeleteMatch(ctx context.Context, tenantID, id string) (*rec.Match, error) {
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var m rec.Match
	err = tx.QueryRow(ctx, `SELECT id,tenant_id,batch_id,document_id,bank_transaction_id,kind,score,explanation,allocated_cents,created_at FROM matches WHERE tenant_id=$1 AND id=$2 FOR UPDATE`, tenantID, id).
		Scan(&m.ID, &m.TenantID, &m.BatchID, &m.DocumentID, &m.BankTransactionID, &m.Kind, &m.Score, &m.Explanation, &m.AllocatedCents, &m.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, shared.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM matches WHERE tenant_id=$1 AND id=$2`, tenantID, id); err != nil {
		return nil, err
	}
	// Al deshacer una asignación el comprobante vuelve a validado (le
	// falta por asignar) salvo que siga totalmente asignado por otros
	// movimientos; cancelado vuelve a revisión.
	if _, err := tx.Exec(ctx, `UPDATE documents d SET status=CASE
		WHEN d.cfdi_status='cancelado' THEN 'requiere_revision'
		WHEN COALESCE((SELECT sum(m.allocated_cents) FROM matches m WHERE m.document_id=d.id AND m.tenant_id=d.tenant_id),0) >= d.total_cents AND d.total_cents>0 THEN 'conciliado'
		ELSE 'validado' END
		WHERE d.tenant_id=$1 AND d.id=$2 AND d.status IN ('conciliado','validado')`, tenantID, m.DocumentID); err != nil {
		return nil, err
	}
	if err := recalcTxnStatus(ctx, tx, tenantID, m.BankTransactionID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &m, nil
}

func recalcTxnStatus(ctx context.Context, tx pgx.Tx, tenantID, txnID string) error {
	var amount, matched int64
	var status string
	err := tx.QueryRow(ctx, `SELECT amount_cents,status FROM bank_transactions WHERE tenant_id=$1 AND id=$2`, tenantID, txnID).Scan(&amount, &status)
	if err != nil {
		return err
	}
	if status == "ignorado" {
		return nil
	}
	if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(m.allocated_cents),0) FROM matches m JOIN documents d ON d.id=m.document_id WHERE m.tenant_id=$1 AND d.tenant_id=$1 AND d.cfdi_status<>'cancelado' AND m.bank_transaction_id=$2`, tenantID, txnID).Scan(&matched); err != nil {
		return err
	}
	abs := amount
	if abs < 0 {
		abs = -abs
	}
	newStatus := "sin_conciliar"
	if matched >= abs && abs > 0 {
		newStatus = "conciliado"
	}
	_, err = tx.Exec(ctx, `UPDATE bank_transactions SET status=$3 WHERE tenant_id=$1 AND id=$2`, tenantID, txnID, newStatus)
	return err
}

// CreateMatches asigna lo que falta de cada comprobante (compatibilidad).
func (r ReconciliationRepo) CreateMatches(ctx context.Context, tenantID, actorID, txnID string, docIDs []string, kind string, scores map[string]int, explanations map[string]string) ([]rec.Match, error) {
	return r.CreateMatchesAllocated(ctx, tenantID, actorID, txnID, docIDs, kind, scores, explanations, nil)
}

// CreateMatchesAllocated: conciliación N-a-1 / 1-a-N con allocated_cents
// por comprobante. Bloquea movimiento y comprobantes (ordenados, sin
// deadlocks) y en la misma transacción impone los dos topes: la suma
// asignada por comprobante nunca supera su total y la suma por
// movimiento nunca supera el cargo. El comprobante pasa a conciliado
// solo cuando queda totalmente asignado; el movimiento, solo cuando el
// cargo queda cubierto. La unicidad es por pareja comprobante+movimiento.
func (r ReconciliationRepo) CreateMatchesAllocated(ctx context.Context, tenantID, actorID, txnID string, docIDs []string, kind string, scores map[string]int, explanations map[string]string, allocations map[string]int64) ([]rec.Match, error) {
	if len(docIDs) == 0 {
		return nil, shared.Validation("elige al menos un comprobante")
	}
	sorted := append([]string(nil), docIDs...)
	sort.Strings(sorted)
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var batchID, txnStatus string
	var amount int64
	err = tx.QueryRow(ctx, `SELECT batch_id,amount_cents,status FROM bank_transactions WHERE tenant_id=$1 AND id=$2 FOR UPDATE`, tenantID, txnID).Scan(&batchID, &amount, &txnStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, shared.ErrNotFound
	}
	if err != nil {
		return nil, mapErr(err)
	}
	if txnStatus == "ignorado" {
		return nil, shared.Validation("ese movimiento está ignorado y no se puede conciliar")
	}
	if amount >= 0 {
		return nil, shared.Validation("ese movimiento es un abono, no un cargo; un gasto se concilia contra el cargo del banco o la tarjeta")
	}
	var already int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(m.allocated_cents),0) FROM matches m JOIN documents d ON d.id=m.document_id WHERE m.tenant_id=$1 AND d.tenant_id=$1 AND d.cfdi_status<>'cancelado' AND m.bank_transaction_id=$2`, tenantID, txnID).Scan(&already); err != nil {
		return nil, err
	}
	var sum int64
	type docInfo struct {
		id        string
		total     int64
		allocated int64
		assign    int64
		status    string
		batch     string
		approval  string
		extemp    bool
		cfdi      string
	}
	var docs []docInfo
	for _, docID := range sorted {
		var d docInfo
		d.id = docID
		err := tx.QueryRow(ctx, `SELECT batch_id,total_cents,status,approval_status,extemporaneous,cfdi_status FROM documents WHERE tenant_id=$1 AND id=$2 FOR UPDATE`, tenantID, docID).Scan(&d.batch, &d.total, &d.status, &d.approval, &d.extemp, &d.cfdi)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, shared.ErrNotFound
		}
		if err != nil {
			return nil, mapErr(err)
		}
		if d.batch != batchID {
			return nil, shared.Validation("el comprobante y el movimiento pertenecen a lotes distintos")
		}
		if d.cfdi == "cancelado" {
			return nil, shared.Validation("un CFDI cancelado ante el SAT no se puede conciliar; queda visible fuera de totales")
		}
		if d.status == "duplicado" {
			return nil, shared.Validation("un comprobante duplicado no se puede conciliar")
		}
		if d.status == "requiere_revision" || d.status == "pendiente" {
			return nil, shared.Validation("un comprobante que requiere revisión no se puede conciliar; corrige sus datos primero")
		}
		if d.approval == "rechazado" {
			return nil, shared.Validation("un comprobante rechazado no se puede conciliar")
		}
		if d.extemp && d.approval == "pendiente" {
			return nil, shared.Validation("un comprobante extemporáneo pendiente de aprobación no se puede conciliar; primero debe aprobarlo el administrador")
		}
		if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(allocated_cents),0) FROM matches WHERE tenant_id=$1 AND document_id=$2`, tenantID, docID).Scan(&d.allocated); err != nil {
			return nil, err
		}
		remaining := d.total - d.allocated
		if remaining <= 0 {
			return nil, shared.Conflict("ese comprobante ya está totalmente conciliado")
		}
		var pairExists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM matches WHERE tenant_id=$1 AND document_id=$2 AND bank_transaction_id=$3)`, tenantID, docID, txnID).Scan(&pairExists); err != nil {
			return nil, err
		}
		if pairExists {
			return nil, shared.Conflict("ese comprobante ya tiene una asignación contra este movimiento; deshazla si quieres cambiar el monto")
		}
		d.assign = remaining
		if alloc, ok := allocations[docID]; ok {
			if alloc <= 0 {
				return nil, shared.Validation("el monto asignado de cada comprobante debe ser mayor a cero")
			}
			if alloc > remaining {
				return nil, shared.Validation(fmt.Sprintf("el monto asignado (%s) supera lo que falta por conciliar de ese comprobante (%s)", shared.Cents(alloc), shared.Cents(remaining)))
			}
			d.assign = alloc
		}
		sum += d.assign
		docs = append(docs, d)
	}
	abs := -amount
	if already+sum > abs {
		return nil, shared.Validation(fmt.Sprintf("la suma asignada (%s) supera el monto del movimiento (%s); asigna montos parciales o elige otro movimiento", shared.Cents(already+sum), shared.Cents(abs)))
	}
	var actor any
	if actorID != "" {
		actor = actorID
	}
	out := []rec.Match{}
	for _, d := range docs {
		m := rec.Match{
			ID: security.NewID(), TenantID: tenantID, BatchID: batchID, DocumentID: d.id,
			BankTransactionID: txnID, Kind: kind, Score: scores[d.id], Explanation: explanations[d.id],
			AllocatedCents: d.assign, DocumentTotalCents: d.total,
		}
		if m.Score == 0 {
			m.Score = 100
		}
		if m.Explanation == "" {
			m.Explanation = "Conciliación manual confirmada por el usuario."
		}
		if d.assign < d.total {
			m.Explanation += fmt.Sprintf(" Asignación parcial: %s de %s del comprobante.", shared.Cents(d.assign), shared.Cents(d.total))
		}
		_, err := tx.Exec(ctx, `INSERT INTO matches(id,tenant_id,batch_id,document_id,bank_transaction_id,kind,score,explanation,allocated_cents,created_by) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
			m.ID, m.TenantID, m.BatchID, m.DocumentID, m.BankTransactionID, m.Kind, m.Score, m.Explanation, m.AllocatedCents, actor)
		if err != nil {
			return nil, mapErr(err)
		}
		newStatus := "validado"
		if d.allocated+d.assign >= d.total {
			newStatus = "conciliado"
		}
		if _, err := tx.Exec(ctx, `UPDATE documents SET status=$3 WHERE tenant_id=$1 AND id=$2`, tenantID, d.id, newStatus); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := recalcTxnStatus(ctx, tx, tenantID, txnID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}
func (r ReconciliationRepo) UnmatchedDocuments(ctx context.Context, tenantID, batchID string) ([]rec.Document, error) {
	docs, err := r.ListDocuments(ctx, tenantID, batchID, "validado", "")
	if err != nil {
		return nil, err
	}
	out := []rec.Document{}
	for _, d := range docs {
		if d.IsCancelled() || d.ApprovalStatus == "rechazado" || (d.Extemporaneous && d.ApprovalStatus == "pendiente") {
			continue
		}
		out = append(out, d)
	}
	return out, nil
}
func (r ReconciliationRepo) UnmatchedTransactions(ctx context.Context, tenantID, batchID string) ([]rec.BankTransaction, error) {
	return r.ListTransactions(ctx, tenantID, batchID, "sin_conciliar")
}

// ---- Dashboard ----
func (r ReconciliationRepo) Dashboard(ctx context.Context, tenantID string) (*rec.Dashboard, error) {
	var d rec.Dashboard
	err := r.Pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM documents WHERE tenant_id=$1 AND status IN ('validado','pendiente','requiere_revision') AND cfdi_status<>'cancelado'),
		(SELECT count(*) FROM documents WHERE tenant_id=$1 AND status='conciliado'),
		(SELECT count(*) FROM documents WHERE tenant_id=$1 AND status='duplicado'),
		(SELECT count(*) FROM documents WHERE tenant_id=$1 AND status='requiere_revision'),
		(SELECT count(*) FROM batches WHERE tenant_id=$1 AND status<>'cerrado'),
		COALESCE((SELECT sum(total_cents) FROM documents d WHERE d.tenant_id=$1 AND d.status IN ('validado','conciliado') AND d.cfdi_status<>'cancelado' AND d.approval_status<>'rechazado' AND NOT (d.extemporaneous AND d.approval_status='pendiente')),0),
		COALESCE((SELECT sum(-amount_cents) FROM bank_transactions WHERE tenant_id=$1 AND amount_cents<0 AND status<>'ignorado'),0),
		(SELECT count(*) FROM documents WHERE tenant_id=$1 AND approval_status='pendiente' AND status<>'duplicado' AND cfdi_status<>'cancelado'),
		(SELECT count(*) FROM documents WHERE tenant_id=$1 AND missing_complement AND status<>'duplicado' AND cfdi_status<>'cancelado')`,
		tenantID).Scan(&d.PorConciliar, &d.Conciliados, &d.Duplicados, &d.RequiereRevision, &d.LotesAbiertos, &d.TotalComprobantes, &d.TotalBanco, &d.AprobacionPendiente, &d.FaltaComplemento)
	if err != nil {
		return nil, err
	}
	d.DiferenciasCents = d.TotalComprobantes - d.TotalBanco
	if d.DiferenciasCents < 0 {
		d.DiferenciasCents = -d.DiferenciasCents
	}
	total := d.PorConciliar + d.Conciliados
	if total > 0 {
		d.PorcentajeConciliado = float64(d.Conciliados) * 100 / float64(total)
	}
	sources, err := r.ListFunding(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	d.SaldosPorFuente = []rec.FundingBalance{}
	for _, f := range sources {
		if !f.Active {
			continue
		}
		d.SaldosPorFuente = append(d.SaldosPorFuente, rec.FundingBalance{
			ID: f.ID, Name: f.Name, Type: f.Type, BalanceCents: f.BalanceCents,
			FixedFundCents: f.FixedFundCents, ComprobadoCents: f.ComprobadoCents,
			PorComprobarCents: f.PorComprobarCents, PorReponerCents: f.PorReponerCents,
			ResponsibleName: f.ResponsibleName, CreditLimitCents: f.CreditLimitCents,
			EntradasCents: f.EntradasCents, SinComprobanteCents: f.SinComprobanteCents,
			TransitoCents: f.TransitoCents, DisponibleCents: f.DisponibleCents,
			DiferenciaCents: f.DiferenciaCents, PorReembolsarCents: f.PorReembolsarCents,
		})
	}
	if strings.TrimSpace(tenantID) == "" {
		return nil, shared.ErrNotFound
	}
	return &d, nil
}
