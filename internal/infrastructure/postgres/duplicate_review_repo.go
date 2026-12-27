package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

const duplicateReviewCols = `id,tenant_id,document_id,COALESCE(original_document_id::text,''),status,reason,
COALESCE(requested_by::text,''),requested_by_name,COALESCE(decided_by::text,''),decided_by_name,
decided_at,decision_reason,restored_status,created_at`

func scanDuplicateReview(row pgx.Row) (*rec.DuplicateReview, error) {
	var r rec.DuplicateReview
	err := row.Scan(&r.ID, &r.TenantID, &r.DocumentID, &r.OriginalDocumentID, &r.Status, &r.Reason,
		&r.RequestedBy, &r.RequestedByName, &r.DecidedBy, &r.DecidedByName,
		&r.DecidedAt, &r.DecisionReason, &r.RestoredStatus, &r.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, shared.ErrNotFound
	}
	if err != nil {
		return nil, mapErr(err)
	}
	return &r, nil
}

func (r ReconciliationRepo) CreateDuplicateReview(ctx context.Context, rev *rec.DuplicateReview) error {
	_, err := r.Pool.Exec(ctx, `INSERT INTO duplicate_reviews(id,tenant_id,document_id,original_document_id,status,reason,requested_by,requested_by_name)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
		rev.ID, rev.TenantID, rev.DocumentID, uuidArg(rev.OriginalDocumentID), rev.Status, rev.Reason,
		uuidArg(rev.RequestedBy), rev.RequestedByName)
	if err != nil {
		// Índice único parcial: una sola solicitud pendiente por comprobante.
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return shared.Conflict("ya hay una solicitud de no duplicado pendiente para ese comprobante")
		}
		return mapErr(err)
	}
	return nil
}

func (r ReconciliationRepo) LatestDuplicateReview(ctx context.Context, tenantID, documentID string) (*rec.DuplicateReview, error) {
	return scanDuplicateReview(r.Pool.QueryRow(ctx, `SELECT `+duplicateReviewCols+`
		FROM duplicate_reviews WHERE tenant_id=$1 AND document_id=$2
		ORDER BY created_at DESC, id DESC LIMIT 1`, tenantID, documentID))
}

// LatestDuplicateReviews trae la última solicitud de cada comprobante en
// una sola consulta (para enriquecer listados sin N+1).
func (r ReconciliationRepo) LatestDuplicateReviews(ctx context.Context, tenantID string, documentIDs []string) (map[string]*rec.DuplicateReview, error) {
	out := map[string]*rec.DuplicateReview{}
	if len(documentIDs) == 0 {
		return out, nil
	}
	rows, err := r.Pool.Query(ctx, `SELECT DISTINCT ON (document_id) `+duplicateReviewCols+`
		FROM duplicate_reviews WHERE tenant_id=$1 AND document_id = ANY($2)
		ORDER BY document_id, created_at DESC, id DESC`, tenantID, documentIDs)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		rev, err := scanDuplicateReview(rows)
		if err != nil {
			return nil, err
		}
		out[rev.DocumentID] = rev
	}
	return out, rows.Err()
}

// DecideDuplicateReviewTx decide y, si se aprueba, restaura el comprobante
// en la misma transacción: nunca queda solicitud aprobada con el documento
// todavía duplicado (ni al revés). El candado de periodo cerrado (trigger
// 000011) también protege este UPDATE.
func (r ReconciliationRepo) DecideDuplicateReviewTx(ctx context.Context, tenantID, reviewID, status, decidedBy, decidedByName, decisionReason string, restored *rec.Document) (*rec.DuplicateReview, error) {
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var current string
	err = tx.QueryRow(ctx, `SELECT status FROM duplicate_reviews WHERE tenant_id=$1 AND id=$2 FOR UPDATE`, tenantID, reviewID).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, shared.ErrNotFound
	}
	if err != nil {
		return nil, mapErr(err)
	}
	if current != rec.DuplicateReviewPending {
		return nil, shared.Conflict("esa solicitud de no duplicado ya fue decidida")
	}
	restoredStatus := ""
	if restored != nil {
		restoredStatus = restored.Status
	}
	if _, err := tx.Exec(ctx, `UPDATE duplicate_reviews
		SET status=$3,decided_by=$4,decided_by_name=$5,decided_at=now(),decision_reason=$6,restored_status=$7
		WHERE tenant_id=$1 AND id=$2`, tenantID, reviewID, status, uuidArg(decidedBy), decidedByName, decisionReason, restoredStatus); err != nil {
		return nil, mapErr(err)
	}
	if restored != nil {
		prepareDocumentForWrite(restored)
		ct, err := tx.Exec(ctx, `UPDATE documents
			SET status=$3,duplicate_of=NULL,review_reason=$4,extemporaneous=$5,
			    approval_status=$6,requires_approval=$7,approval_reason=$8,
			    tax_cents=$9,iva_cents=$10,ieps_cents=$11,creditable_iva_cents=$12,
			    non_creditable_iva_cents=$13,pending_creditable_iva_cents=$14,
			    payment_complement_uuid=$15,has_payment_complement=$16,missing_complement=$17,
			    cfdi_type=$18,cfdi_relation_type=$19,related_cfdi_uuids=$20,
			    extraction_provenance=$21,extraction_raw_snapshot=$22,
			    cfdi_status=$23,sat_checked_at=$24,sat_message=$25,deductible=$26,deductible_reason=$27
			WHERE tenant_id=$1 AND id=$2 AND status='duplicado'`,
			tenantID, restored.ID, restored.Status, restored.ReviewReason, restored.Extemporaneous,
			restored.ApprovalStatus, restored.RequiresApproval, restored.ApprovalReason,
			restored.TaxCents, restored.IVACents, restored.IEPSCents, restored.CreditableIVACents,
			restored.NonCreditableIVACents, restored.PendingCreditableIVACents,
			restored.PaymentComplementUUID, restored.HasPaymentComplement, restored.MissingComplement,
			restored.CFDIType, restored.CFDIRelationType, relatedUUIDsArg(restored),
			restored.ExtractionProvenance, restored.ExtractionRawSnapshot,
			restored.CFDIStatus, restored.SATCheckedAt, restored.SATMessage, restored.Deductible, restored.DeductibleReason)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return nil, shared.Conflict("ese comprobante tiene el mismo UUID de CFDI que el original ya registrado; dos comprobantes con el mismo UUID no pueden contar a la vez. Déjalo como duplicado o corrige el UUID contra el XML si fue captura errónea")
			}
			return nil, mapErr(err)
		}
		if ct.RowsAffected() == 0 {
			return nil, shared.Conflict("ese comprobante ya no está marcado como duplicado")
		}
	}
	rev, err := scanDuplicateReview(tx.QueryRow(ctx, `SELECT `+duplicateReviewCols+` FROM duplicate_reviews WHERE tenant_id=$1 AND id=$2`, tenantID, reviewID))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, mapErr(err)
	}
	return rev, nil
}
