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

// duplicateReviewRepo es opcional a propósito: no se amplía rec.Repository
// para no romper los fakes existentes; el repo real de Postgres lo cumple.
type duplicateReviewRepo interface {
	CreateDuplicateReview(ctx context.Context, r *rec.DuplicateReview) error
	LatestDuplicateReview(ctx context.Context, tenantID, documentID string) (*rec.DuplicateReview, error)
	DecideDuplicateReviewTx(ctx context.Context, tenantID, reviewID, status, decidedBy, decidedByName, decisionReason string, restored *rec.Document) (*rec.DuplicateReview, error)
}

func (s IngestionService) dupRepo() (duplicateReviewRepo, error) {
	r, ok := s.Repo.(duplicateReviewRepo)
	if !ok || r == nil {
		return nil, shared.Validation("la revisión de duplicados no está disponible en este servidor")
	}
	return r, nil
}

// sameCFDIUUIDConflict: dos comprobantes con el mismo UUID de CFDI no
// pueden contar a la vez (índice único 000018). Error en español, nunca
// el error SQL crudo.
func (s IngestionService) sameCFDIUUIDConflict(ctx context.Context, a Actor, d *rec.Document) error {
	if !validCFDIUUID(d.UUID) {
		return nil
	}
	existing, err := s.findExistingByUUID(ctx, a.TenantID, d.UUID, d.ID)
	if err != nil {
		return err
	}
	if existing != nil {
		return shared.Conflict("ese comprobante tiene el mismo UUID de CFDI que el original ya registrado; dos comprobantes con el mismo UUID no pueden contar a la vez. Déjalo como duplicado o corrige el UUID contra el XML si fue captura errónea")
	}
	return nil
}

// RequestNotDuplicate marca un duplicado como posible falso positivo.
// Quien captura/contador/aprobador solicita con motivo obligatorio; la
// decisión es solo del administrador, nunca de quien solicitó.
// Mientras tanto el comprobante sigue duplicado y no suma.
func (s IngestionService) RequestNotDuplicate(ctx context.Context, a Actor, documentID, reason string) (*rec.DuplicateReview, error) {
	switch a.Role {
	case "admin", "contador", "digitalizador", "aprobador":
	default:
		return nil, shared.Validation("tu rol puede consultar, pero no marcar un comprobante como no duplicado; avisa a quien captura o al contador")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, shared.Validation("escribe el motivo: por qué no es duplicado (por ejemplo, dos compras iguales el mismo día con folios o cargos distintos)")
	}
	repo, err := s.dupRepo()
	if err != nil {
		return nil, err
	}
	d, err := s.Repo.GetDocument(ctx, a.TenantID, documentID)
	if err != nil {
		return nil, err // otro tenant = no encontrado (404)
	}
	if d.Status != "duplicado" && d.DuplicateOf == nil {
		return nil, shared.Validation("ese comprobante no está marcado como duplicado; no necesita esta solicitud")
	}
	if d.CFDIStatus == "cancelado" {
		return nil, shared.Validation("ese CFDI está cancelado ante el SAT; no se restaura como gasto aunque no sea duplicado")
	}
	if err := s.sameCFDIUUIDConflict(ctx, a, d); err != nil {
		return nil, err
	}
	if err := s.ensureBatchOpen(ctx, a.TenantID, d.BatchID); err != nil {
		return nil, err
	}
	if latest, err := repo.LatestDuplicateReview(ctx, a.TenantID, documentID); err == nil && latest != nil {
		if latest.Status == rec.DuplicateReviewPending {
			return nil, shared.Conflict(fmt.Sprintf("ya hay una solicitud de no duplicado pendiente, pedida por %s; espera a que el administrador la decida", latest.RequestedByName))
		}
		if latest.Status == rec.DuplicateReviewApproved && d.Status != "duplicado" && d.DuplicateOf == nil {
			return nil, shared.Conflict("ese comprobante ya fue aprobado como no duplicado")
		}
		// Si volvió a marcarse duplicado contra otro original, puede
		// pedirse una revisión nueva: la aprobada anterior no lo bloquea.
	} else if err != nil && !errors.Is(err, shared.ErrNotFound) {
		return nil, err
	}
	originalID := ""
	if d.DuplicateOf != nil {
		originalID = *d.DuplicateOf
	}
	rev := &rec.DuplicateReview{
		ID: security.NewID(), TenantID: a.TenantID, DocumentID: documentID,
		OriginalDocumentID: originalID, Status: rec.DuplicateReviewPending,
		Reason: reason, RequestedBy: a.ID, RequestedByName: a.Name,
	}
	if err := repo.CreateDuplicateReview(ctx, rev); err != nil {
		return nil, err
	}
	s.audit(ctx, a, "no_duplicado_solicitado", fmt.Sprintf("%s marcó como posible no duplicado el comprobante de %s (%s) y pidió revisión; sigue fuera de totales hasta que el administrador decida. Motivo: %s",
		a.Name, shared.Cents(d.TotalCents), labelDoc(d), reason))
	return repo.LatestDuplicateReview(ctx, a.TenantID, documentID)
}

// DecideNotDuplicate: solo el administrador, nunca quien solicitó (si
// quien marcó es el administrador, decide otro administrador). Al aprobar, el comprobante se revalida
// con las demás reglas (finalize sin la marca de duplicado): puede quedar
// validado y conciliable, o requiere_revision por otro motivo (extemporáneo
// pendiente, foto por confirmar, aritmética, fecha). Al rechazar, sigue
// duplicado fuera de totales. Todo en una transacción en el repo.
func (s IngestionService) DecideNotDuplicate(ctx context.Context, a Actor, documentID, decision, reason string) (*rec.Document, *rec.DuplicateReview, error) {
	if err := requireAdminDecision(a, "decidir si un comprobante no es duplicado"); err != nil {
		return nil, nil, err
	}
	decision = strings.ToLower(strings.TrimSpace(decision))
	switch decision {
	case "aprobar", "approved":
		decision = rec.DuplicateReviewApproved
	case "rechazar", "rejected":
		decision = rec.DuplicateReviewRejected
	}
	if decision != rec.DuplicateReviewApproved && decision != rec.DuplicateReviewRejected {
		return nil, nil, shared.Validation("la decisión debe ser aprobado o rechazado")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, nil, shared.Validation("escribe el motivo de la decisión: qué revisaste contra el original")
	}
	repo, err := s.dupRepo()
	if err != nil {
		return nil, nil, err
	}
	d, err := s.Repo.GetDocument(ctx, a.TenantID, documentID)
	if err != nil {
		return nil, nil, err
	}
	if err := s.ensureBatchOpen(ctx, a.TenantID, d.BatchID); err != nil {
		return nil, nil, err
	}
	rev, err := repo.LatestDuplicateReview(ctx, a.TenantID, documentID)
	if err != nil {
		return nil, nil, err
	}
	if rev == nil || rev.Status != rec.DuplicateReviewPending {
		return nil, nil, shared.Conflict("no hay una solicitud de no duplicado pendiente para ese comprobante; primero se marca con motivo en Ver duplicados")
	}
	if rev.RequestedBy != "" && rev.RequestedBy == a.ID {
		return nil, nil, shared.Validation("no puedes decidir tu propia solicitud de no duplicado; la aprueba o rechaza otro administrador")
	}
	if d.CreatedBy != "" && d.CreatedBy == a.ID {
		return nil, nil, shared.Validation("no puedes decidir el no duplicado de un comprobante que tú capturaste; lo decide otro administrador")
	}
	if decision == rec.DuplicateReviewApproved && d.CFDIStatus == "cancelado" {
		return nil, nil, shared.Validation("ese CFDI está cancelado ante el SAT; no se restaura como gasto aunque no sea duplicado")
	}
	if decision == rec.DuplicateReviewApproved {
		if err := s.sameCFDIUUIDConflict(ctx, a, d); err != nil {
			return nil, nil, err
		}
	}
	// Restaurar un no-duplicado lo regresa a totales y puede validar:
	// consume fondos, así que finalize y la decisión van dentro del
	// candado de su fuente.
	release, err := s.lockFunding(ctx, a.TenantID, d.FundingSourceID)
	if err != nil {
		return nil, nil, err
	}
	defer release()
	if err := s.ensureBatchOpen(ctx, a.TenantID, d.BatchID); err != nil {
		return nil, nil, err
	}
	fresh, err := s.Repo.GetDocument(ctx, a.TenantID, documentID)
	if err != nil {
		return nil, nil, err
	}
	if fresh.Status != d.Status || fresh.TotalCents != d.TotalCents || fresh.FundingSourceID != d.FundingSourceID {
		return nil, nil, shared.Conflict("el comprobante cambió mientras lo decidías; recarga la pantalla y revisa el dato actual")
	}
	d = fresh
	var restored *rec.Document
	if decision == rec.DuplicateReviewApproved {
		if d.Status != "duplicado" && d.DuplicateOf == nil {
			return nil, nil, shared.Conflict("ese comprobante ya no está marcado como duplicado")
		}
		cp := *d
		cp.DuplicateOf = nil
		cp.DuplicateExempt = true
		cp.Status = ""
		cp.ReviewReason = ""
		if err := s.finalize(ctx, &cp, false, ""); err != nil {
			return nil, nil, err
		}
		if cp.Status == "duplicado" || cp.DuplicateOf != nil {
			return nil, nil, shared.Conflict("no se pudo restaurar el comprobante; sigue marcado duplicado")
		}
		restored = &cp
	}
	decided, err := repo.DecideDuplicateReviewTx(ctx, a.TenantID, rev.ID, decision, a.ID, a.Name, reason, restored)
	if err != nil {
		return nil, nil, err
	}
	if decision == rec.DuplicateReviewApproved {
		s.audit(ctx, a, "no_duplicado_aprobado", fmt.Sprintf("%s aprobó como NO duplicado el comprobante de %s (%s), solicitado por %s: regresa a la tabla principal sumando con estado %s y el original deja de contar este duplicado. Motivo de la solicitud: %s. Motivo de la decisión: %s",
			a.Name, shared.Cents(d.TotalCents), labelDoc(d), rev.RequestedByName, restored.Status, rev.Reason, reason))
	} else {
		s.audit(ctx, a, "no_duplicado_rechazado", fmt.Sprintf("%s rechazó la solicitud de no duplicado del comprobante de %s (%s), solicitada por %s: sigue duplicado y fuera de totales. Motivo de la solicitud: %s. Motivo de la decisión: %s",
			a.Name, shared.Cents(d.TotalCents), labelDoc(d), rev.RequestedByName, rev.Reason, reason))
	}
	doc, err := s.Repo.GetDocument(ctx, a.TenantID, documentID)
	if err != nil {
		return nil, decided, err
	}
	return doc, decided, nil
}
