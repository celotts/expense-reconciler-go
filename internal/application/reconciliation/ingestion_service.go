package reconciliation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"expense-reconciler-go/internal/application/ports"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/domain/tenant"
	"expense-reconciler-go/internal/infrastructure/security"
)

type IngestionService struct {
	Repo       rec.Repository
	Tenants    tenant.Repository // opcional en pruebas; valida RFC receptor y política
	Storage    ports.FileStorage
	Extractor  ports.DocumentExtractor
	Audit      AuditFunc
	SATEnabled bool
	SATVerify  func(ctx context.Context, uuid, issuer, receiver string, totalCents int64) (string, string, error)
}

func (s IngestionService) audit(ctx context.Context, a Actor, action, summary string) {
	if s.Audit != nil {
		s.Audit(ctx, a.TenantID, a.ID, a.Name, action, summary)
	}
}

// extemporaneousReason explica los dos periodos; ejercicioAnterior es
// error (otro año fiscal), extemporáneo del mismo ejercicio es advertencia
// que exige aprobación de contador o admin.
func extemporaneousReason(d *rec.Document, batch *rec.Batch) (reason string, ejercicioAnterior bool) {
	docY, docM, ok := rec.DocumentPeriod(*d)
	if !ok || batch == nil {
		return "", false
	}
	docLabel := rec.PeriodLabel(docY, docM)
	batchLabel := rec.PeriodLabel(batch.PeriodYear, batch.PeriodMonth)
	if docY < batch.PeriodYear {
		return fmt.Sprintf("El comprobante es de %s, de un ejercicio anterior al lote de %s: requiere aprobación del contador antes de registrarlo en este lote.", docLabel, batchLabel), true
	}
	return fmt.Sprintf("El comprobante es de %s y se está procesando en el lote de %s: llegó extemporáneo y requiere aprobación de contador o administrador.", docLabel, batchLabel), false
}

// dateIssue: fecha futura, sin fecha (si no viene pendiente de lectura) o
// fecha inválida dejan el comprobante en requiere_revision.
func dateIssue(d *rec.Document, pending bool) string {
	if d.IssuedAt == nil || strings.TrimSpace(*d.IssuedAt) == "" {
		if pending {
			return "" // ya queda pendiente por la lectura; no pisar ese motivo
		}
		return "Falta la fecha del comprobante: captúrala como está impresa para ubicarlo en su periodo."
	}
	issued, err := time.Parse("2006-01-02", strings.TrimSpace(*d.IssuedAt))
	if err != nil {
		return fmt.Sprintf("La fecha capturada (%s) no es válida: debe ser AAAA-MM-DD según lo impreso en el comprobante.", strings.TrimSpace(*d.IssuedAt))
	}
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if issued.After(today) {
		return fmt.Sprintf("La fecha del comprobante (%s) es futura: revisa la captura contra el original; un comprobante de fecha futura no debe entrar todavía.", issued.Format("2006-01-02"))
	}
	return ""
}

// findingNote resume el hallazgo grave para la auditoría ("" si no hay).
func findingNote(d *rec.Document) string {
	switch {
	case d.Status == "duplicado":
		return " Hallazgo: quedó marcado como duplicado y no cuenta en los totales."
	case d.Extemporaneous && d.ApprovalStatus == "pendiente":
		return " Hallazgo: extemporáneo, aprobación pendiente de contador o administrador."
	case d.Extemporaneous:
		return " Hallazgo: extemporáneo."
	}
	return ""
}

// resolveFunding fija el origen del dinero: el elegido o, por defecto, el
// del lote. La fuente debe existir en la misma empresa (tenant del JWT);
// otra empresa se ve como no encontrada. Devuelve el motivo de fondos (""
// si alcanza o si el tipo no bloquea: banco/efectivo).
func (s IngestionService) resolveFunding(ctx context.Context, d *rec.Document, batch *rec.Batch) (string, error) {
	if s.Repo == nil {
		return "", nil
	}
	if d.FundingSourceID == "" && batch != nil {
		d.FundingSourceID = batch.FundingSourceID
	}
	if d.FundingSourceID == "" {
		return "Falta elegir el origen del dinero: banco, caja chica, tarjeta, efectivo empleado o anticipo.", nil
	}
	var src *rec.FundingSource
	var err error
	func() {
		defer func() { _ = recover() }()
		src, err = s.Repo.GetFunding(ctx, d.TenantID, d.FundingSourceID)
	}()
	if err != nil || src == nil {
		return "", shared.Validation("el origen del dinero elegido no existe en esta empresa; elige una fuente válida")
	}
	d.FundingSourceName, d.FundingType, d.FundingResponsibleName = src.Name, src.Type, src.ResponsibleName
	if (src.Type == "anticipo" || src.Type == "efectivo_empleado") && strings.TrimSpace(src.ResponsibleName) != "" {
		d.ResponsibleName = src.ResponsibleName
	}
	var reserved int64
	if d.ID != "" {
		var existing *rec.Document
		func() {
			defer func() { _ = recover() }()
			existing, _ = s.Repo.GetDocument(ctx, d.TenantID, d.ID)
		}()
		if existing != nil && existing.FundingSourceID == d.FundingSourceID &&
			existing.ApprovalStatus != "rechazado" {
			// Solo se suma de vuelta lo que los agregados vivos de la
			// fuente ya descontaron por este mismo comprobante. Si el
			// disponible actual todavía no lo incluye (p. ej. quedó en
			// revisión sin fondos), no se inventa una reserva: aprobar
			// revalida contra los fondos reales de ahora y se bloquea.
			var counted int64
			switch {
			case existing.Status == "pendiente" || existing.Status == "requiere_revision":
				counted = src.PorComprobarCents
			case (existing.Status == "validado" || existing.Status == "conciliado") &&
				!(existing.Extemporaneous && existing.ApprovalStatus == "pendiente"):
				// Un extemporáneo pendiente aún no entra en comprobado:
				// aprobarlo consume fondos de ahora, sin reserva previa.
				if src.Type == "tarjeta" {
					counted = src.MatchedCents + src.SinCargoCents
				} else {
					counted = src.ComprobadoCents
				}
			}
			if counted > existing.TotalCents {
				counted = existing.TotalCents
			}
			if counted > 0 {
				reserved = counted
			}
		}
	}
	return rec.FundingIssue(*src, d.TotalCents, reserved, d.ResponsibleName, d.Currency), nil
}

// finalize applies duplicate-content detection and the arithmetic gate.
// Prioridad de motivos: duplicado > aritmética > RFC receptor > lectura
// pendiente > total > fecha > extemporáneo sin aprobar > foto > validado.
// La aprobación extemporánea se marca aunque haya un motivo más grave,
// para que al corregirlo no entre sin aprobación; el estado y el motivo
// de revisión conservan el motivo más grave.
func (s IngestionService) finalize(ctx context.Context, d *rec.Document, pending bool, pendingReason string) error {
	batch := s.applyCustody(ctx, d)
	d.IssuerRFC = rec.NormalizeRFC(d.IssuerRFC)
	d.ReceiverRFC = rec.NormalizeRFC(d.ReceiverRFC)
	// Si ya no es extemporáneo y la aprobación pendiente era solo por
	// extemporáneo, se reevalúa la política (pudo corregirse la fecha).
	if !d.Extemporaneous && d.ApprovalStatus == "pendiente" && d.ApproverID == "" &&
		(strings.Contains(d.ApprovalReason, "extemporáneo") || strings.Contains(d.ApprovalReason, "ejercicio anterior")) {
		d.ApprovalStatus, d.RequiresApproval, d.ApprovalReason = "", false, ""
	}
	receiverMismatch := s.applyAccounting(ctx, d)
	if d.Currency == "" {
		d.Currency = "MXN"
	}
	fundingIssue, fundingErr := s.resolveFunding(ctx, d, batch)
	if fundingErr != nil {
		return fundingErr
	}
	// Sin fondos nunca hay autoaprobación por política (applyAccounting ya
	// pudo marcar aprobado): queda pendiente aunque otro motivo más grave
	// (duplicado/aritmética) decida el estado final.
	if fundingIssue != "" && d.ApprovalStatus != "rechazado" {
		d.RequiresApproval = true
		d.ApprovalStatus = "pendiente"
		d.ApproverID, d.ApproverName, d.ApprovedAt = "", "", nil
		d.ApprovalReason = fundingIssue
	}
	if d.SubtotalCents == 0 && d.TaxCents == 0 && d.DiscountCents == 0 && d.TotalCents != 0 && !pending {
		d.SubtotalCents = d.TotalCents
	}
	// Extemporáneo: nunca auto-aprueba por política. Solo se conserva una
	// aprobación ya dada por contador/admin (ApproverID presente); editar
	// el comprobante no reabre esa aprobación.
	extempReason := ""
	if d.Extemporaneous {
		extempReason, _ = extemporaneousReason(d, batch)
		d.RequiresApproval = true
		if !(d.ApprovalStatus == "aprobado" && d.ApproverID != "") {
			d.ApprovalStatus = "pendiente"
			d.ApproverID, d.ApproverName, d.ApprovedAt = "", "", nil
			if extempReason != "" {
				d.ApprovalReason = extempReason
			}
		}
	}
	defer func() { d.Findings = rec.EvaluateFindings(*d, batch, time.Now()) }()
	// Ya aprobado como no duplicado: editar o releer no lo vuelve a marcar.
	if !d.DuplicateExempt && s.Repo != nil && d.ID != "" {
		if repo, ok := s.Repo.(duplicateReviewRepo); ok {
			if rev, err := repo.LatestDuplicateReview(ctx, d.TenantID, d.ID); err == nil && rev != nil && rev.Status == rec.DuplicateReviewApproved {
				d.DuplicateExempt = true
			}
		}
	}
	if s.Repo != nil && !d.DuplicateExempt {
		if dup, err := s.Repo.FindDuplicateContent(ctx, d); err == nil && dup != nil {
			d.Status = "duplicado"
			d.DuplicateOf = &dup.ID
			d.ReviewReason = "Parece el mismo comprobante que uno ya registrado (mismo emisor, folio/UUID, total y fecha). No cuenta en los totales."
			return nil
		}
	}
	// Fondos antes que aritmética/fecha: el hallazgo SIN_FONDOS_FUENTE
	// debe verse y el gasto no entra validado ni aprobado en silencio.
	// (El duplicado ya salió arriba: sigue duplicado y no suma.)
	if fundingIssue != "" {
		d.Status = "requiere_revision"
		d.ReviewReason = fundingIssue
		return nil
	}
	if reason := rec.ArithmeticGateWithRetentions(d.SubtotalCents, d.TaxCents, d.DiscountCents, d.RetentionISRCents, d.RetentionIVACents, d.TotalCents); reason != "" {
		d.Status = "requiere_revision"
		d.ReviewReason = reason
		return nil
	}
	if receiverMismatch != "" {
		d.Status = "requiere_revision"
		d.ReviewReason = receiverMismatch
		return nil
	}
	if pending {
		d.Status = "requiere_revision"
		d.ReviewReason = pendingReason
		return nil
	}
	if d.TotalCents <= 0 {
		d.Status = "requiere_revision"
		d.ReviewReason = "Falta capturar el total del comprobante."
		return nil
	}
	if reason := dateIssue(d, pending); reason != "" {
		d.Status = "requiere_revision"
		d.ReviewReason = reason
		return nil
	}
	if d.Extemporaneous && d.ApprovalStatus == "pendiente" {
		d.Status = "requiere_revision"
		d.ReviewReason = extempReason
		return nil
	}
	if d.Origin == "foto" && d.ExtractionStatus == "completada" {
		d.Status = "requiere_revision"
		d.ReviewReason = "Foto de ticket: la lectura automática nunca auto-aprueba. Confirma los datos contra el original."
		return nil
	}
	d.Status = "validado"
	d.ReviewReason = ""
	return nil
}

// applyAccounting aplica Fase 1: CFDI receptor/PPD, deducible, IVA
// acreditable/no acreditable y política de aprobación. Devuelve motivo si
// el RFC receptor no es el de la empresa. Sin validación SAT en línea.
func (s IngestionService) applyAccounting(ctx context.Context, d *rec.Document) string {
	d.PaymentMethod = strings.ToUpper(strings.TrimSpace(d.PaymentMethod))
	isCFDI := d.Kind == "cfdi" || d.UUID != ""
	if d.CFDIStatus == "" {
		if isCFDI {
			d.CFDIStatus = "desconocido"
		} else {
			d.CFDIStatus = "no_aplica"
		}
	}
	d.MissingComplement = d.PaymentMethod == "PPD" && !d.HasPaymentComplement
	var tenantRFC string
	limit := int64(500000)
	if s.Tenants != nil {
		if t, err := s.Tenants.GetByID(ctx, d.TenantID); err == nil && t != nil {
			tenantRFC = rec.NormalizeRFC(t.RFC)
			limit = t.ApprovalLimitCents
		}
	}
	mismatch := ""
	if isCFDI && tenantRFC != "" && d.ReceiverRFC != "" && d.ReceiverRFC != tenantRFC {
		mismatch = fmt.Sprintf("El RFC receptor del CFDI (%s) no es el de la empresa (%s); no es deducible para esta empresa hasta corregirlo o pedir refacturación.", d.ReceiverRFC, tenantRFC)
		f := false
		d.Deductible = &f
		d.DeductibleReason = mismatch
	}
	if d.Deductible == nil {
		v := isCFDI && d.UUID != "" && mismatch == "" && d.CFDIStatus != "cancelado"
		d.Deductible = &v
		if d.DeductibleReason == "" {
			if v {
				d.DeductibleReason = "CFDI con UUID a nombre de la empresa; el contador debe confirmar vigencia (sin validación SAT en línea)."
			} else if d.CFDIStatus == "cancelado" {
				d.DeductibleReason = "CFDI marcado cancelado: no deducible."
			} else {
				d.DeductibleReason = "Sin CFDI: no deducible por defecto. Pide factura CFDI a nombre de la empresa para deducirlo."
			}
		}
	}
	if d.CreditableIVACents == 0 && d.NonCreditableIVACents == 0 && d.TaxCents > 0 {
		if *d.Deductible {
			d.CreditableIVACents = d.TaxCents
		} else {
			d.NonCreditableIVACents = d.TaxCents
		}
	}
	if d.ApprovalStatus == "" {
		d.RequiresApproval = rec.RequiresApprovalByPolicy(d.TotalCents, limit)
		if d.RequiresApproval {
			d.ApprovalStatus = "pendiente"
			if d.ApprovalReason == "" {
				d.ApprovalReason = fmt.Sprintf("Supera el límite de aprobación de %s; lo aprueba contador o admin, no quien lo capturó.", shared.Cents(limit))
			}
		} else {
			d.ApprovalStatus = "aprobado"
			if d.ApprovalReason == "" {
				d.ApprovalReason = "Aprobado por política: dentro del límite de la empresa."
			}
		}
	}
	return mismatch
}

// ApproveDocument: contador/admin aprueba o rechaza; nadie aprueba lo suyo.
func (s IngestionService) ApproveDocument(ctx context.Context, a Actor, id, decision, reason string) (*rec.Document, error) {
	if a.Role != "admin" && a.Role != "contador" && a.Role != "aprobador" {
		return nil, shared.Validation("solo contador, aprobador o administrador puede aprobar o rechazar gastos")
	}
	decision = strings.ToLower(strings.TrimSpace(decision))
	if decision != "aprobado" && decision != "rechazado" {
		return nil, shared.Validation("la decisión debe ser aprobado o rechazado")
	}
	if decision == "rechazado" && strings.TrimSpace(reason) == "" {
		return nil, shared.Validation("escribe el motivo del rechazo")
	}
	d, err := s.Repo.GetDocument(ctx, a.TenantID, id)
	if err != nil {
		return nil, err
	}
	if err := s.ensureBatchOpen(ctx, a.TenantID, d.BatchID); err != nil {
		return nil, err
	}
	if d.CreatedBy != "" && d.CreatedBy == a.ID {
		return nil, shared.Validation("no puedes aprobar un gasto que tú mismo capturaste; lo aprueba otra persona con rol contador o admin")
	}
	// Extemporáneo se recalcula contra el lote, no se confía solo en la
	// bandera guardada.
	batch, _ := s.Repo.GetBatch(ctx, a.TenantID, d.BatchID)
	extemp := d.Extemporaneous || rec.IsExtemporaneous(*d, batch)
	if extemp && a.Role == "aprobador" {
		return nil, shared.Validation("un comprobante extemporáneo solo lo aprueba o rechaza contador o administrador, no el rol aprobador")
	}
	if extemp && decision == "aprobado" && strings.TrimSpace(reason) == "" {
		return nil, shared.Validation("escribe el motivo para aprobar un comprobante extemporáneo: por qué se registra en este lote")
	}
	if decision == "rechazado" && d.Status == "conciliado" {
		return nil, shared.Conflict("ese comprobante ya está conciliado; deshaz la conciliación antes de rechazarlo")
	}
	if decision == "aprobado" {
		if issue, ferr := s.resolveFunding(ctx, d, batch); ferr != nil {
			return nil, ferr
		} else if issue != "" {
			return nil, shared.Validation(issue + " No se puede aprobar hasta resolverlo.")
		}
	}
	now := time.Now()
	d.ApprovalStatus = decision
	d.ApproverID = a.ID
	d.ApproverName = a.Name
	d.ApprovedAt = &now
	if strings.TrimSpace(reason) != "" {
		d.ApprovalReason = strings.TrimSpace(reason)
	} else if decision == "aprobado" {
		d.ApprovalReason = "Aprobado por " + a.Name + "."
	}
	if decision == "aprobado" && extemp && d.Status == "requiere_revision" &&
		(strings.Contains(d.ReviewReason, "extemporáneo") || strings.Contains(d.ReviewReason, "ejercicio anterior")) {
		// El único motivo de revisión era el extemporáneo ya autorizado.
		d.Status = "validado"
		d.ReviewReason = ""
	}
	if decision == "rechazado" && d.Status != "duplicado" {
		d.Status = "requiere_revision"
		d.ReviewReason = "Rechazado por " + a.Name + ": " + strings.TrimSpace(reason)
	}
	d.Extemporaneous = extemp
	d.Findings = rec.EvaluateFindings(*d, batch, time.Now())
	if err := s.Repo.UpdateDocument(ctx, d); err != nil {
		return nil, err
	}
	action := "gasto_aprobado"
	if decision == "rechazado" {
		action = "gasto_rechazado"
	}
	s.audit(ctx, a, action, fmt.Sprintf("%s %s el gasto de %s (%s), responsable %s. Motivo: %s", a.Name, decision, shared.Cents(d.TotalCents), labelDoc(d), d.ResponsibleName, d.ApprovalReason))
	return s.Repo.GetDocument(ctx, a.TenantID, id)
}

func ValidateDocumentFields(d *rec.Document) error {
	if d.IssuerRFC != "" && !rec.ValidRFC(d.IssuerRFC) {
		return shared.Validation("el RFC del emisor no tiene un formato válido")
	}
	if d.ReceiverRFC != "" && !rec.ValidRFC(d.ReceiverRFC) {
		return shared.Validation("el RFC del receptor no tiene un formato válido")
	}
	if d.IssuedAt != nil && *d.IssuedAt != "" {
		if _, err := time.Parse("2006-01-02", *d.IssuedAt); err != nil {
			return shared.Validation("la fecha del comprobante debe ser AAAA-MM-DD")
		}
	}
	if !rec.ValidCFDIStatus(d.CFDIStatus) {
		return shared.Validation("el estado CFDI debe ser vigente, cancelado, desconocido o no_aplica")
	}
	if d.PaymentMethod != "" && d.PaymentMethod != "PUE" && d.PaymentMethod != "PPD" {
		return shared.Validation("el método de pago debe ser PUE o PPD")
	}
	if d.TotalCents < 0 || d.SubtotalCents < 0 || d.TaxCents < 0 || d.DiscountCents < 0 || d.RetentionISRCents < 0 || d.RetentionIVACents < 0 || d.CreditableIVACents < 0 || d.NonCreditableIVACents < 0 {
		return shared.Validation("los montos del comprobante no pueden ser negativos")
	}
	return nil
}

// ensureBatchOpen: un lote cerrado es periodo cerrado; nada entra ni cambia.
func (s IngestionService) ensureBatchOpen(ctx context.Context, tenantID, batchID string) error {
	b, err := s.Repo.GetBatch(ctx, tenantID, batchID)
	if err != nil {
		return err
	}
	if b.Status == "cerrado" {
		return shared.Conflict("ese lote está cerrado; reábrelo con un motivo o usa un lote complementario")
	}
	return ensureAccountingPeriodOpen(ctx, s.Repo, tenantID, b.PeriodYear, b.PeriodMonth)
}

func (s IngestionService) CreateManual(ctx context.Context, a Actor, d *rec.Document) (*rec.Document, error) {
	if err := s.ensureBatchOpen(ctx, a.TenantID, d.BatchID); err != nil {
		return nil, err
	}
	if d.Kind == "" {
		d.Kind = "manual"
	}
	if !rec.ValidKind(d.Kind) {
		return nil, shared.Validation("el tipo de comprobante debe ser cfdi, ticket, factura o manual")
	}
	if err := ValidateDocumentFields(d); err != nil {
		return nil, err
	}
	d.ID = security.NewID()
	d.TenantID = a.TenantID
	d.CreatedBy = a.ID
	if d.ResponsibleName == "" {
		d.ResponsibleName = a.Name
	}
	d.ExtractionStatus = "no_aplica"
	if err := s.finalize(ctx, d, false, ""); err != nil {
		return nil, err
	}
	if err := s.Repo.CreateDocument(ctx, d); err != nil {
		return nil, err
	}
	s.audit(ctx, a, "comprobante_capturado", fmt.Sprintf("%s capturó un comprobante de %s (%s) con estado %s.%s", a.Name, shared.Cents(d.TotalCents), labelDoc(d), d.Status, findingNote(d)))
	return s.Repo.GetDocument(ctx, a.TenantID, d.ID)
}

func labelDoc(d *rec.Document) string {
	if d.IssuerName != "" {
		return d.IssuerName
	}
	if d.Folio != "" {
		return "folio " + d.Folio
	}
	return d.Kind
}

func (s IngestionService) UpdateDocument(ctx context.Context, a Actor, d *rec.Document) (*rec.Document, error) {
	existing, err := s.Repo.GetDocument(ctx, a.TenantID, d.ID)
	if err != nil {
		return nil, err
	}
	if existing.Status == "conciliado" {
		return nil, shared.Conflict("ese comprobante ya está conciliado; deshaz la conciliación antes de corregirlo")
	}
	if err := s.ensureBatchOpen(ctx, a.TenantID, existing.BatchID); err != nil {
		return nil, err
	}
	if d.CFDIStatus != "" && d.CFDIStatus != existing.CFDIStatus && a.Role == "digitalizador" {
		return nil, shared.Validation("el estado del CFDI (vigente/cancelado) solo lo cambia contador o administrador")
	}
	d.TenantID = a.TenantID
	d.BatchID = existing.BatchID
	if d.FundingSourceID == "" {
		d.FundingSourceID = existing.FundingSourceID
	}
	d.CreatedBy = existing.CreatedBy
	if d.ResponsibleName == "" {
		d.ResponsibleName = existing.ResponsibleName
	}
	// La aprobación no se cambia editando datos; solo por ApproveDocument.
	d.ApprovalStatus, d.RequiresApproval = existing.ApprovalStatus, existing.RequiresApproval
	d.ApproverID, d.ApproverName, d.ApprovedAt, d.ApprovalReason = existing.ApproverID, existing.ApproverName, existing.ApprovedAt, existing.ApprovalReason
	if d.CFDIStatus == "" {
		d.CFDIStatus = existing.CFDIStatus
	}
	if d.Kind == "" {
		d.Kind = existing.Kind
	}
	if !rec.ValidKind(d.Kind) {
		return nil, shared.Validation("el tipo de comprobante no es válido")
	}
	if err := ValidateDocumentFields(d); err != nil {
		return nil, err
	}
	pending := d.TotalCents <= 0
	d.ExtractionStatus = existing.ExtractionStatus
	if !pending && d.ExtractionStatus == "pendiente" {
		d.ExtractionStatus = "completada"
	}
	d.DuplicateOf = nil
	if err := s.finalize(ctx, d, pending, "Falta capturar el total del comprobante."); err != nil {
		return nil, err
	}
	if err := s.Repo.UpdateDocument(ctx, d); err != nil {
		return nil, err
	}
	s.audit(ctx, a, "comprobante_corregido", fmt.Sprintf("%s corrigió/clasificó el comprobante %s; estado %s, total %s, cuenta %s, centro de costo %s, deducible %v, IVA acreditable %s, no acreditable %s, CFDI %s.%s", a.Name, labelDoc(d), d.Status, shared.Cents(d.TotalCents), d.AccountingAccount, d.CostCenter, d.Deductible != nil && *d.Deductible, shared.Cents(d.CreditableIVACents), shared.Cents(d.NonCreditableIVACents), d.CFDIStatus, findingNote(d)))
	return s.Repo.GetDocument(ctx, a.TenantID, d.ID)
}

// ReprocessResult reports whether re-reading the stored original produced
// usable data. Updated=false means the document data was left as it was.
type ReprocessResult struct {
	Document *rec.Document `json:"document"`
	Updated  bool          `json:"updated"`
	Message  string        `json:"message"`
}

// ReprocessDocument re-reads the stored original (never alters it, never
// re-uploads, so the SHA-256 duplicate guard is not triggered) and applies
// the extracted data only when the reading brings a total. On failure the
// captured data stays untouched and the review reason explains why.
func (s IngestionService) ReprocessDocument(ctx context.Context, a Actor, id string) (*ReprocessResult, error) {
	existing, err := s.Repo.GetDocument(ctx, a.TenantID, id)
	if err != nil {
		return nil, err
	}
	if existing.Status == "conciliado" {
		return nil, shared.Conflict("ese comprobante ya está conciliado; deshaz la conciliación antes de volver a leerlo")
	}
	if err := s.ensureBatchOpen(ctx, a.TenantID, existing.BatchID); err != nil {
		return nil, err
	}
	if existing.StoragePath == "" {
		return nil, shared.Validation("este comprobante no tiene archivo original guardado; captura o corrige sus datos a mano")
	}
	data, err := s.Storage.Read(ctx, existing.StoragePath)
	if err != nil {
		return nil, shared.Validation("no se pudo leer el archivo original guardado; el comprobante quedó como estaba")
	}
	if existing.SHA256 != "" {
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != existing.SHA256 {
			return nil, shared.Conflict("el archivo original guardado no coincide con su huella SHA-256; no se tocó el comprobante, revisa el almacenamiento")
		}
	}

	fail := func(reason string) (*ReprocessResult, error) {
		// Keep every captured field; only refresh the review reason when the
		// document is already waiting for review.
		if existing.Status == "requiere_revision" || existing.Status == "pendiente" {
			kept := *existing
			kept.Status = "requiere_revision"
			kept.ReviewReason = reason
			if kept.ExtractionStatus != "error" {
				kept.ExtractionStatus = "pendiente"
			}
			if err := s.Repo.UpdateDocument(ctx, &kept); err != nil {
				return nil, err
			}
			existing = &kept
		}
		s.audit(ctx, a, "comprobante_relectura_fallida", fmt.Sprintf("%s intentó volver a leer el comprobante %s y no se pudo; quedó como estaba. Motivo: %s", a.Name, labelDoc(existing), reason))
		return &ReprocessResult{Document: existing, Updated: false, Message: reason}, nil
	}

	ext := strings.ToLower(filepath.Ext(existing.FileName))
	var extracted *ports.Extracted
	if ext == ".xml" || strings.Contains(existing.Mime, "xml") {
		extracted, err = ParseCFDI(data)
		if err != nil {
			return fail("No se pudo leer el XML como CFDI; captura los datos a mano. Detalle: " + err.Error())
		}
	} else {
		if s.Extractor == nil {
			return fail("La lectura automática no está disponible; captura los datos del comprobante para validarlo.")
		}
		extracted, err = s.Extractor.Extract(ctx, existing.FileName, existing.Mime, data)
		if err != nil || extracted == nil {
			return fail("No se pudo leer automáticamente; verifica que Ollama esté encendido en tu Mac y vuelve a intentarlo, o captura los datos del comprobante.")
		}
	}
	if extracted.Pending || extracted.TotalCents <= 0 {
		reason := strings.TrimSpace(extracted.Reason)
		if reason == "" {
			reason = "No se pudo leer automáticamente; captura los datos del comprobante para validarlo."
		}
		// Conserva lo que sí se leyó (emisor, folio, fecha) sin pisar lo
		// capturado a mano ni inventar el total que falta.
		merged := *existing
		if merged.IssuerRFC == "" {
			merged.IssuerRFC = extracted.IssuerRFC
		}
		if merged.IssuerName == "" {
			merged.IssuerName = extracted.IssuerName
		}
		if merged.ReceiverRFC == "" {
			merged.ReceiverRFC = extracted.ReceiverRFC
		}
		if merged.Folio == "" {
			merged.Folio = extracted.Folio
		}
		if merged.UUID == "" {
			merged.UUID = extracted.UUID
		}
		if merged.IssuedAt == nil && extracted.IssuedAt != "" {
			v := extracted.IssuedAt
			merged.IssuedAt = &v
		}
		if merged.Kind == "" || merged.Kind == "ticket" {
			if extracted.Kind != "" {
				merged.Kind = extracted.Kind
			}
		}
		existing = &merged
		return fail(reason)
	}

	updated := *existing
	category, description := existing.Category, existing.Description
	applyExtracted(&updated, extracted)
	updated.Category = category
	updated.AccountingAccount, updated.CostCenter = existing.AccountingAccount, existing.CostCenter
	updated.Deductible, updated.DeductibleReason = existing.Deductible, existing.DeductibleReason
	updated.CreditableIVACents, updated.NonCreditableIVACents = existing.CreditableIVACents, existing.NonCreditableIVACents
	updated.ResponsibleName, updated.ApprovalStatus, updated.RequiresApproval = existing.ResponsibleName, existing.ApprovalStatus, existing.RequiresApproval
	updated.ApproverID, updated.ApproverName, updated.ApprovedAt, updated.ApprovalReason = existing.ApproverID, existing.ApproverName, existing.ApprovedAt, existing.ApprovalReason
	if existing.CFDIStatus == "vigente" || existing.CFDIStatus == "cancelado" {
		updated.CFDIStatus = existing.CFDIStatus
	}
	if updated.Description == "" {
		updated.Description = description
	}
	updated.ExtractionStatus = "completada"
	updated.DuplicateOf = nil
	if err := ValidateDocumentFields(&updated); err != nil {
		return fail("La lectura automática trajo datos no válidos (" + err.Error() + "); el comprobante quedó como estaba, captura los datos a mano.")
	}
	if err := s.finalize(ctx, &updated, false, ""); err != nil {
		return nil, err
	}
	if err := s.Repo.UpdateDocument(ctx, &updated); err != nil {
		return nil, err
	}
	saved, err := s.Repo.GetDocument(ctx, a.TenantID, updated.ID)
	if err != nil {
		return nil, err
	}
	msg := fmt.Sprintf("Se volvió a leer el original y se actualizaron los datos: total %s, estado %s.", shared.Cents(saved.TotalCents), saved.Status)
	if saved.ReviewReason != "" {
		msg += " Motivo de revisión: " + saved.ReviewReason
	}
	s.audit(ctx, a, "comprobante_releido", fmt.Sprintf("%s volvió a leer el comprobante %s desde su original intacto; quedó con estado %s y total %s.%s", a.Name, labelDoc(saved), saved.Status, shared.Cents(saved.TotalCents), findingNote(saved)))
	return &ReprocessResult{Document: saved, Updated: true, Message: msg}, nil
}

type UploadFile struct {
	Name string
	Mime string
	Data []byte
}
type UploadResult struct {
	Document *rec.Document
	Err      error
}

var allowedExt = map[string]string{
	".xml": "application/xml", ".pdf": "application/pdf",
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".webp": "image/webp", ".heic": "image/heic", ".heif": "image/heif", ".avif": "image/avif", ".tif": "image/tiff", ".tiff": "image/tiff", ".bmp": "image/bmp", ".gif": "image/gif",
}

// magicMatches verifica la firma real del archivo, no solo la extensión:
// un HTML renombrado a .jpg no entra.
func magicMatches(ext string, data []byte) bool {
	has := func(prefix ...byte) bool { return bytes.HasPrefix(data, prefix) }
	switch ext {
	case ".jpg", ".jpeg":
		return has(0xFF, 0xD8, 0xFF)
	case ".png":
		return has(0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A)
	case ".gif":
		return has('G', 'I', 'F', '8')
	case ".bmp":
		return has('B', 'M')
	case ".pdf":
		return has('%', 'P', 'D', 'F', '-')
	case ".webp":
		return len(data) > 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP"
	case ".tif", ".tiff":
		return has('I', 'I', 0x2A, 0) || has('M', 'M', 0, 0x2A)
	case ".heic", ".heif", ".avif":
		if len(data) < 12 || string(data[4:8]) != "ftyp" {
			return false
		}
		brand := string(data[8:12])
		return map[string]bool{"heic": true, "heix": true, "hevc": true, "heim": true, "heis": true,
			"hevm": true, "hevs": true, "mif1": true, "mif2": true, "msf1": true, "avif": true, "avis": true}[brand]
	case ".xml":
		trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))
		return bytes.HasPrefix(trimmed, []byte("<"))
	}
	return false
}

func (s IngestionService) Upload(ctx context.Context, a Actor, batchID string, files []UploadFile) ([]UploadResult, error) {
	return s.UploadWithFunding(ctx, a, batchID, "", files)
}

func (s IngestionService) UploadWithFunding(ctx context.Context, a Actor, batchID, fundingSourceID string, files []UploadFile) ([]UploadResult, error) {
	if err := s.ensureBatchOpen(ctx, a.TenantID, batchID); err != nil {
		return nil, err
	}
	if len(files) > 50 {
		return nil, shared.Validation("sube máximo 50 archivos por vez")
	}
	if len(files) == 0 {
		return nil, shared.Validation("no llegó ningún archivo")
	}
	results := RunOrdered(WorkerPool{Workers: 1}, len(files), func(i int) UploadResult {
		doc, err := s.uploadOne(ctx, a, batchID, fundingSourceID, files[i])
		return UploadResult{Document: doc, Err: err}
	})
	extemp, duplicados := 0, 0
	for _, r := range results {
		if r.Document == nil {
			continue
		}
		if r.Document.Extemporaneous {
			extemp++
		}
		if r.Document.Status == "duplicado" {
			duplicados++
		}
	}
	if extemp > 0 || duplicados > 0 {
		s.audit(ctx, a, "comprobantes_hallazgos", fmt.Sprintf("%s subió %d archivo(s): %d extemporáneo(s) y %d duplicado(s) requieren atención.", a.Name, len(files), extemp, duplicados))
	}
	return results, nil
}

func (s IngestionService) uploadOne(ctx context.Context, a Actor, batchID, fundingSourceID string, f UploadFile) (*rec.Document, error) {
	ext := strings.ToLower(filepath.Ext(f.Name))
	mime, ok := allowedExt[ext]
	if !ok {
		return nil, shared.Validation(fmt.Sprintf("el archivo %s no es de un tipo permitido (XML, PDF, JPG, PNG, WEBP o HEIC)", f.Name))
	}
	if len(f.Data) == 0 {
		return nil, shared.Validation(fmt.Sprintf("el archivo %s está vacío", f.Name))
	}
	if len(f.Data) > 15<<20 {
		return nil, shared.Validation(fmt.Sprintf("el archivo %s supera el límite de 15 MB", f.Name))
	}
	if !magicMatches(ext, f.Data) {
		return nil, shared.Validation(fmt.Sprintf("el archivo %s no coincide con su extensión %s; parece otro tipo de archivo renombrado", f.Name, ext))
	}
	sum := sha256.Sum256(f.Data)
	sha := hex.EncodeToString(sum[:])
	if existing, err := s.Repo.FindBySHA256(ctx, a.TenantID, sha); err == nil && existing != nil {
		return nil, shared.Conflict(fmt.Sprintf("el archivo %s ya se había subido antes (mismo contenido); no se guardó otra copia", f.Name))
	}
	d := &rec.Document{
		ID: security.NewID(), TenantID: a.TenantID, BatchID: batchID, FundingSourceID: fundingSourceID, CreatedBy: a.ID, ResponsibleName: a.Name,
		FileName: filepath.Base(f.Name), Mime: mime, SizeBytes: int64(len(f.Data)), SHA256: sha,
		Currency: "MXN",
	}
	pending := false
	pendingReason := ""
	if ext == ".xml" {
		ext2, err := ParseCFDI(f.Data)
		if err != nil {
			d.Kind = "cfdi"
			d.ExtractionStatus = "error"
			pending = true
			pendingReason = "No se pudo leer el XML como CFDI; captura los datos a mano. Detalle: " + err.Error()
		} else {
			applyExtracted(d, ext2)
			d.ExtractionStatus = "completada"
		}
	} else {
		ext2, err := s.Extractor.Extract(ctx, f.Name, mime, f.Data)
		if err != nil || ext2 == nil {
			ext2 = &ports.Extracted{Kind: "ticket", Currency: "MXN", Pending: true, Reason: "No se pudo leer automáticamente; captura los datos del comprobante."}
		}
		applyExtracted(d, ext2)
		pending = ext2.Pending
		pendingReason = ext2.Reason
		if pending {
			d.ExtractionStatus = "pendiente"
		} else {
			d.ExtractionStatus = "completada"
		}
	}
	path, err := s.Storage.Save(ctx, a.TenantID, batchID, d.ID, f.Name, f.Data)
	if err != nil {
		return nil, err
	}
	d.StoragePath = path
	d.HasOriginal = true
	if err := s.finalize(ctx, d, pending, pendingReason); err != nil {
		_ = s.Storage.Delete(ctx, path)
		return nil, err
	}
	if err := s.Repo.CreateDocument(ctx, d); err != nil {
		_ = s.Storage.Delete(ctx, path)
		if strings.Contains(err.Error(), "ya existe") {
			return nil, shared.Conflict(fmt.Sprintf("el archivo %s ya se había subido antes (mismo contenido)", f.Name))
		}
		return nil, err
	}
	if s.SATEnabled && d.UUID != "" {
		_, _ = s.VerifySAT(ctx, a, d.ID)
	}
	s.audit(ctx, a, "comprobante_subido", fmt.Sprintf("%s subió %s (%s) y quedó con estado %s. El original se guardó sin cambios.%s", a.Name, d.FileName, labelDoc(d), d.Status, findingNote(d)))
	return s.Repo.GetDocument(ctx, a.TenantID, d.ID)
}

func applyExtracted(d *rec.Document, e *ports.Extracted) {
	d.Kind = e.Kind
	if d.Kind == "" {
		d.Kind = "ticket"
	}
	d.IssuerRFC, d.IssuerName, d.ReceiverRFC = e.IssuerRFC, e.IssuerName, e.ReceiverRFC
	d.Folio, d.UUID = e.Folio, e.UUID
	if e.IssuedAt != "" {
		v := e.IssuedAt
		d.IssuedAt = &v
	}
	d.SubtotalCents, d.TaxCents, d.DiscountCents, d.TotalCents = e.SubtotalCents, e.TaxCents, e.DiscountCents, e.TotalCents
	if e.Currency != "" {
		d.Currency = e.Currency
	}
	d.Description = e.Description
	d.PaymentForm, d.PaymentMethod, d.CFDIUse = e.PaymentForm, e.PaymentMethod, e.CFDIUse
	d.RetentionISRCents, d.RetentionIVACents = e.RetentionISRCents, e.RetentionIVACents
}

// ParseCFDI reads a real CFDI 4.0 XML (namespaces ignored by local name),
// homologado con cfdi_parser.py de feat/cfdi-40-parser: versión 4.0
// obligatoria, rechazo anti-XXE, Emisor/Receptor con RFC y Fecha.
// Incluye forma/método de pago, uso CFDI y retenciones ISR/IVA del nodo
// Impuestos principal (no las de cada concepto).
func ParseCFDI(data []byte) (*ports.Extracted, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("el archivo XML está vacío")
	}
	upper := bytes.ToUpper(data)
	if bytes.Contains(upper, []byte("<!DOCTYPE")) || bytes.Contains(upper, []byte("<!ENTITY")) {
		return nil, fmt.Errorf("XML rechazado por seguridad (XXE/entidades)")
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	out := &ports.Extracted{Kind: "cfdi", Currency: "MXN"}
	var concepts []string
	var stack []string
	found := false
	version := ""
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("XML inválido")
		}
		if ee, ok := tok.(xml.EndElement); ok {
			if len(stack) > 0 && stack[len(stack)-1] == ee.Name.Local {
				stack = stack[:len(stack)-1]
			}
			continue
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		attr := func(name string) string {
			for _, a := range se.Attr {
				if strings.EqualFold(a.Name.Local, name) {
					return a.Value
				}
			}
			return ""
		}
		parse := func(s string) int64 {
			c, err := shared.ParseDecimal(s)
			if err != nil {
				return 0
			}
			return int64(c)
		}
		parent := ""
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		grand := ""
		if len(stack) > 1 {
			grand = stack[len(stack)-2]
		}
		switch se.Name.Local {
		case "Comprobante":
			found = true
			version = strings.TrimSpace(attr("Version"))
			out.Folio = strings.TrimSpace(attr("Serie") + attr("Folio"))
			if f := attr("Fecha"); len(f) >= 10 {
				out.IssuedAt = f[:10]
			}
			out.SubtotalCents = parse(attr("SubTotal"))
			out.DiscountCents = parse(attr("Descuento"))
			out.TotalCents = parse(attr("Total"))
			out.PaymentForm = attr("FormaPago")
			out.PaymentMethod = strings.ToUpper(attr("MetodoPago"))
			if m := attr("Moneda"); m != "" {
				out.Currency = m
			}
		case "Emisor":
			if parent == "Comprobante" {
				out.IssuerRFC = attr("Rfc")
				out.IssuerName = attr("Nombre")
				out.IssuerRegimen = attr("RegimenFiscal")
			}
		case "Receptor":
			if parent == "Comprobante" {
				out.ReceiverRFC = attr("Rfc")
				out.CFDIUse = attr("UsoCFDI")
			}
		case "Impuestos":
			if parent == "Comprobante" {
				if v := attr("TotalImpuestosTrasladados"); v != "" {
					out.TaxCents = parse(v)
				}
			}
		case "Traslado":
			if parent == "Traslados" && grand == "Impuestos" && len(stack) == 3 {
				switch attr("Impuesto") {
				case "002":
					out.IVACents += parse(attr("Importe"))
				case "003":
					out.IEPSCents += parse(attr("Importe"))
				}
			}
		case "Retencion":
			// Solo retenciones del total: Comprobante > Impuestos > Retenciones > Retencion
			if parent == "Retenciones" && grand == "Impuestos" && len(stack) == 3 {
				// Impuesto: 001=ISR, 002=IVA (catálogo SAT)
				switch attr("Impuesto") {
				case "001":
					out.RetentionISRCents += parse(attr("Importe"))
				case "002":
					out.RetentionIVACents += parse(attr("Importe"))
				}
			}
		case "Concepto":
			if desc := attr("Descripcion"); desc != "" {
				concepts = append(concepts, desc)
			}
		case "TimbreFiscalDigital":
			out.UUID = attr("UUID")
		}
		stack = append(stack, se.Name.Local)
	}
	if !found {
		return nil, fmt.Errorf("no es un CFDI (falta el nodo Comprobante)")
	}
	if version != "4.0" {
		return nil, fmt.Errorf("versión de CFDI no soportada: %q. Se requiere 4.0", version)
	}
	if out.IssuerRFC == "" || out.ReceiverRFC == "" {
		return nil, fmt.Errorf("el CFDI no contiene RFC de Emisor o Receptor")
	}
	if out.IssuedAt == "" {
		return nil, fmt.Errorf("el CFDI no contiene el atributo Fecha")
	}
	if out.IVACents+out.IEPSCents > 0 {
		out.TaxCents = out.IVACents + out.IEPSCents
	} else {
		out.IVACents = out.TaxCents
	}
	out.Description = strings.Join(concepts, "; ")
	return out, nil
}

// ---- Bank transactions ----

func RowHash(batchID, date, desc, ref string, amount int64, balance *int64) string {
	bal := ""
	if balance != nil {
		bal = fmt.Sprint(*balance)
	}
	h := sha256.Sum256([]byte(strings.Join([]string{batchID, date, strings.TrimSpace(desc), strings.TrimSpace(ref), fmt.Sprint(amount), bal}, "|")))
	return hex.EncodeToString(h[:])
}

func (s IngestionService) CreateTransaction(ctx context.Context, a Actor, t *rec.BankTransaction) (*rec.BankTransaction, error) {
	if err := s.ensureBatchOpen(ctx, a.TenantID, t.BatchID); err != nil {
		return nil, err
	}
	if len(t.Description) > 500 || len(t.Reference) > 200 {
		return nil, shared.Validation("la descripción o la referencia es demasiado larga")
	}
	if _, err := time.Parse("2006-01-02", t.TxnDate); err != nil {
		return nil, shared.Validation("la fecha del movimiento debe ser AAAA-MM-DD")
	}
	t.ID = security.NewID()
	t.TenantID = a.TenantID
	t.Status = "sin_conciliar"
	t.RowHash = RowHash(t.BatchID, t.TxnDate, t.Description, t.Reference, t.AmountCents, t.BalanceCents)
	if exists, _ := s.Repo.TransactionRowExists(ctx, a.TenantID, t.BatchID, t.RowHash); exists {
		return nil, shared.Conflict("ese movimiento ya existe en el lote")
	}
	if err := s.Repo.CreateTransaction(ctx, t); err != nil {
		return nil, err
	}
	s.audit(ctx, a, "movimiento_capturado", fmt.Sprintf("%s capturó un movimiento del banco por %s (%s).", a.Name, shared.Cents(t.AmountCents), t.Description))
	return s.Repo.GetTransaction(ctx, a.TenantID, t.ID)
}

type ImportResult struct {
	Imported   int      `json:"imported"`
	Duplicates int      `json:"duplicates"`
	Errors     []string `json:"errors"`
}

func normalizeHeader(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	var b strings.Builder
	for _, r := range h {
		switch r {
		case 'á':
			r = 'a'
		case 'é':
			r = 'e'
		case 'í':
			r = 'i'
		case 'ó':
			r = 'o'
		case 'ú':
			r = 'u'
		case 'ñ':
			r = 'n'
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func ParseBankDate(s string) (string, error) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{"2006-01-02", "02/01/2006", "2/1/2006", "02-01-2006", "2-1-2006", "2006/01/02", "02/01/06", "2/1/06", "02-01-06", "2-1-06"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Format("2006-01-02"), nil
		}
	}
	// strip time part
	if len(s) > 10 {
		return ParseBankDate(s[:10])
	}
	return "", fmt.Errorf("fecha no reconocida %q", s)
}

// ParseBankCSV parses flexible bank CSVs. Cargo is money out (negative),
// abono is money in; a single monto/importe column is taken as signed.
func ParseBankCSV(data []byte) ([]rec.BankTransaction, []string, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	// delimiter sniffing from first line
	first := string(data)
	if i := strings.IndexByte(first, '\n'); i >= 0 {
		first = first[:i]
	}
	delim := ','
	if strings.Count(first, ";") > strings.Count(first, ",") {
		delim = ';'
	} else if strings.Count(first, "\t") > strings.Count(first, ",") {
		delim = '\t'
	}
	r := csv.NewReader(bytes.NewReader(data))
	r.Comma = delim
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true
	records, err := r.ReadAll()
	if err != nil {
		return nil, nil, shared.Validation("no se pudo leer el CSV: " + err.Error())
	}
	if len(records) < 2 {
		return nil, nil, shared.Validation("el CSV no trae movimientos")
	}
	if len(records) > 20001 {
		return nil, nil, shared.Validation("el CSV trae más de 20,000 movimientos; divídelo por periodo")
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return nil, nil, shared.Validation("ese archivo no parece un CSV de texto")
	}
	idx := map[string]int{}
	for i, h := range records[0] {
		idx[normalizeHeader(h)] = i
	}
	col := func(names ...string) int {
		for _, n := range names {
			if i, ok := idx[n]; ok {
				return i
			}
		}
		return -1
	}
	cDate := col("fecha", "date", "fechamovimiento", "fechaoperacion")
	cDesc := col("descripcion", "concepto", "description", "detalle", "movimiento")
	cRef := col("referencia", "reference", "ref", "folio", "autorizacion")
	cCargo := col("cargo", "cargos", "retiro", "retiros", "debito")
	cAbono := col("abono", "abonos", "deposito", "depositos", "credito")
	cMonto := col("monto", "importe", "amount", "cantidad")
	cSaldo := col("saldo", "balance", "saldofinal")
	if cDate < 0 || (cCargo < 0 && cAbono < 0 && cMonto < 0) {
		return nil, nil, shared.Validation("el CSV debe traer columnas de fecha y de cargo/abono o monto")
	}
	get := func(row []string, i int) string {
		if i < 0 || i >= len(row) {
			return ""
		}
		return strings.TrimSpace(row[i])
	}
	var out []rec.BankTransaction
	var errs []string
	for ln, row := range records[1:] {
		line := ln + 2
		if len(row) == 0 || strings.Join(row, "") == "" {
			continue
		}
		date, err := ParseBankDate(get(row, cDate))
		if err != nil {
			errs = append(errs, fmt.Sprintf("línea %d: %s", line, err))
			continue
		}
		var amount int64
		if cMonto >= 0 && get(row, cMonto) != "" {
			c, err := shared.ParseDecimal(get(row, cMonto))
			if err != nil {
				errs = append(errs, fmt.Sprintf("línea %d: monto inválido", line))
				continue
			}
			amount = int64(c)
		} else {
			var cargo, abono int64
			if v := get(row, cCargo); v != "" {
				c, err := shared.ParseDecimal(v)
				if err != nil {
					errs = append(errs, fmt.Sprintf("línea %d: cargo inválido", line))
					continue
				}
				cargo = int64(c)
				if cargo < 0 {
					cargo = -cargo
				}
			}
			if v := get(row, cAbono); v != "" {
				c, err := shared.ParseDecimal(v)
				if err != nil {
					errs = append(errs, fmt.Sprintf("línea %d: abono inválido", line))
					continue
				}
				abono = int64(c)
				if abono < 0 {
					abono = -abono
				}
			}
			amount = abono - cargo
		}
		var balance *int64
		if v := get(row, cSaldo); v != "" {
			if c, err := shared.ParseDecimal(v); err == nil {
				b := int64(c)
				balance = &b
			}
		}
		out = append(out, rec.BankTransaction{
			TxnDate: date, Description: get(row, cDesc), Reference: get(row, cRef),
			AmountCents: amount, BalanceCents: balance, Status: "sin_conciliar",
		})
	}
	return out, errs, nil
}

func (s IngestionService) ImportCSV(ctx context.Context, a Actor, batchID string, data []byte) (*ImportResult, error) {
	batch, err := s.Repo.GetBatch(ctx, a.TenantID, batchID)
	if err != nil {
		return nil, err
	}
	if batch.Status == "cerrado" {
		return nil, shared.Conflict("ese lote está cerrado; reábrelo con un motivo o usa un lote complementario")
	}
	var txns []rec.BankTransaction
	var errs []string
	if bytes.HasPrefix(data, []byte("%PDF")) {
		txns, errs, err = ParseBankPDF(ctx, data)
	} else {
		txns, errs, err = ParseBankCSV(data)
	}
	if err != nil {
		return nil, err
	}
	res := &ImportResult{Errors: errs}
	if res.Errors == nil {
		res.Errors = []string{}
	}
	for i := range txns {
		t := &txns[i]
		t.ID = security.NewID()
		t.TenantID = a.TenantID
		t.BatchID = batchID
		t.RowHash = RowHash(batchID, t.TxnDate, t.Description, t.Reference, t.AmountCents, t.BalanceCents)
		if exists, _ := s.Repo.TransactionRowExists(ctx, a.TenantID, batchID, t.RowHash); exists {
			res.Duplicates++
			continue
		}
		if err := s.Repo.CreateTransaction(ctx, t); err != nil {
			if strings.Contains(err.Error(), "ya existe") {
				res.Duplicates++
			} else {
				res.Errors = append(res.Errors, err.Error())
			}
			continue
		}
		res.Imported++
	}
	s.audit(ctx, a, "banco_importado", fmt.Sprintf("%s importó el estado de cuenta al lote %s: %d movimiento(s) nuevo(s), %d duplicado(s), %d error(es).", a.Name, batch.Folio, res.Imported, res.Duplicates, len(res.Errors)))
	return res, nil
}

// ParseBankPDF extrae texto del PDF del banco (pdftotext) y reconoce
// renglones con fecha y monto. El último monto del renglón suele ser saldo.
func ParseBankPDF(ctx context.Context, data []byte) ([]rec.BankTransaction, []string, error) {
	dir, err := os.MkdirTemp("", "bankpdf-*")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(dir)
	in := filepath.Join(dir, "estado.pdf")
	if err := os.WriteFile(in, data, 0o600); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "pdftotext", "-layout", in, "-")
	var buf, errBuf bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &buf, n: 8 << 20}
	cmd.Stderr = &limitedWriter{w: &errBuf, n: 64 << 10}
	if err := cmd.Run(); err != nil {
		if strings.Contains(strings.ToLower(errBuf.String()), "password") {
			return nil, nil, shared.Validation("el PDF del banco está protegido con contraseña; quítale la contraseña o sube el CSV del banco")
		}
		return nil, nil, shared.Validation("no se pudo leer el PDF del banco; puede estar dañado o protegido. Prueba con el CSV o un PDF con texto")
	}
	if strings.TrimSpace(buf.String()) == "" {
		return nil, nil, shared.Validation("el PDF no trae texto que se pueda leer (parece foto o escaneo); sube el PDF original del banco o el CSV")
	}
	return parseBankPDFText(buf.String())
}

// parseBankPDFText reconoce renglones de estados de cuenta mexicanos:
// fechas 15/01/2026, 5/1/26, 15 ENE, 15/ENE/2026, 15 de enero de 2026;
// montos $1,160.00, 1234.56, 1,160 y negativos con signo, guion al final
// o paréntesis. SALDO ANTERIOR/INICIAL/FINAL no es movimiento. Si el
// encabezado trae columnas CARGO/ABONO/SALDO, el signo sale de la columna
// donde cae cada monto (en -layout las columnas conservan su posición);
// sin encabezado se usa la regla anterior: primer monto = movimiento,
// último = saldo, y con tres montos cargo/abono/saldo.
func parseBankPDFText(text string) ([]rec.BankTransaction, []string, error) {
	mes := `(?:ENE(?:RO)?|FEB(?:RERO)?|MAR(?:ZO)?|ABR(?:IL)?|MAY(?:O)?|JUN(?:IO)?|JUL(?:IO)?|AGO(?:STO)?|SEP(?:T(?:IEMBRE)?)?|OCT(?:UBRE)?|NOV(?:IEMBRE)?|DIC(?:IEMBRE)?)`
	dateRe := regexp.MustCompile(`(?i)(\d{1,2}(?:\s+de)?[-/ ]` + mes + `(?:\s+de)?[-/ ]?\d{0,4}|` + mes + `[-/ ]\d{1,2}(?:,)?[-/ ]\d{2,4}|\d{1,2}[/-]\d{1,2}[/-]\d{2,4}|\d{4}-\d{2}-\d{2})`)
	amtRe := regexp.MustCompile(`\(?-?\$?\s?(?:\d{1,3}(?:,\d{3})+(?:\.\d{2})?|\d+\.\d{2})\)?-?`)
	parseAmt := func(v string) int64 {
		v = strings.TrimSpace(v)
		neg := strings.HasPrefix(v, "(") || strings.HasSuffix(v, "-")
		v = strings.Trim(v, "()")
		v = strings.TrimSpace(strings.ReplaceAll(v, "$", ""))
		v = strings.TrimSuffix(v, "-")
		c, _ := shared.ParseDecimal(v)
		if neg && c > 0 {
			c = -c
		}
		return int64(c)
	}
	abs := func(v int64) int64 {
		if v < 0 {
			return -v
		}
		return v
	}
	// Posiciones (centro) de las columnas del encabezado, si aparece.
	cargoCol, abonoCol, saldoCol := -1, -1, -1
	var txns []rec.BankTransaction
	var errs []string
	addErr := func(format string, args ...any) {
		if len(errs) < 20 {
			errs = append(errs, fmt.Sprintf(format, args...))
		}
	}
	for i, line := range strings.Split(text, "\n") {
		up := strings.ToUpper(line)
		if (strings.Contains(up, "CARGO") || strings.Contains(up, "RETIRO")) &&
			(strings.Contains(up, "ABONO") || strings.Contains(up, "DEPÓSITO") || strings.Contains(up, "DEPOSITO")) {
			centro := func(palabras ...string) int {
				for _, w := range palabras {
					if j := strings.Index(up, w); j >= 0 {
						return j + len(w)/2
					}
				}
				return -1
			}
			cargoCol = centro("CARGO", "RETIRO")
			abonoCol = centro("ABONO", "DEPÓSITO", "DEPOSITO")
			saldoCol = centro("SALDO")
			continue
		}
		if strings.Contains(up, "SALDO ANTERIOR") || strings.Contains(up, "SALDO FINAL") ||
			strings.Contains(up, "SALDO INICIAL") || strings.Contains(up, "SALDO AL CORTE") {
			continue
		}
		dm := dateRe.FindString(line)
		if dm == "" {
			continue
		}
		locs := amtRe.FindAllStringIndex(line, -1)
		if len(locs) == 0 {
			addErr("línea %d: trae fecha pero ningún monto reconocible", i+1)
			continue
		}
		date, err := ParseBankDate(normalizePDFDate(dm))
		if err != nil {
			addErr("línea %d: fecha no reconocida (%s)", i+1, strings.TrimSpace(dm))
			continue
		}
		amts := make([]int64, len(locs))
		for k, loc := range locs {
			amts[k] = parseAmt(line[loc[0]:loc[1]])
		}
		var amount int64
		var balance *int64
		if cargoCol >= 0 && abonoCol >= 0 {
			for k, loc := range locs {
				centro := (loc[0] + loc[1]) / 2
				// Columna más cercana entre cargo, abono y saldo.
				col, dist := "cargo", abs64(centro-cargoCol)
				if d := abs64(centro - abonoCol); d < dist {
					col, dist = "abono", d
				}
				if saldoCol >= 0 {
					if d := abs64(centro - saldoCol); d < dist {
						col = "saldo"
					}
				}
				switch col {
				case "cargo":
					amount -= abs(amts[k])
				case "abono":
					amount += abs(amts[k])
				case "saldo":
					b := amts[k]
					balance = &b
				}
			}
		} else {
			amount = amts[0]
			if len(amts) > 1 {
				b := amts[len(amts)-1]
				balance = &b
				if len(amts) > 2 {
					// cargo y abono en columnas: abono - cargo
					amount = abs(amts[1]) - abs(amts[0])
				}
			}
		}
		desc := strings.TrimSpace(amtRe.ReplaceAllString(dateRe.ReplaceAllString(line, ""), ""))
		desc = strings.Join(strings.Fields(desc), " ")
		if desc == "" {
			desc = "Movimiento del estado de cuenta"
		}
		txns = append(txns, rec.BankTransaction{TxnDate: date, Description: desc, AmountCents: amount, BalanceCents: balance, Status: "sin_conciliar"})
	}
	if len(txns) == 0 {
		return nil, errs, shared.Validation("no se reconocieron movimientos en el PDF: revisa que sea el estado de cuenta con texto (no foto ni escaneo) y renglones con fecha y monto; si tu banco da CSV, prueba con el CSV")
	}
	return txns, errs, nil
}

func abs64(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

type limitedWriter struct {
	w io.Writer
	n int64
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > l.n {
		p = p[:l.n]
	}
	l.n -= int64(len(p))
	return l.w.Write(p)
}

func normalizePDFDate(s string) string {
	months := map[string]string{"ENE": "01", "FEB": "02", "MAR": "03", "ABR": "04", "MAY": "05", "JUN": "06", "JUL": "07", "AGO": "08", "SEP": "09", "OCT": "10", "NOV": "11", "DIC": "12"}
	up := strings.ToUpper(s)
	for name, num := range months {
		if strings.Contains(up, name) {
			parts := regexp.MustCompile(`\d+`).FindAllString(up, -1)
			if len(parts) >= 1 {
				year := fmt.Sprintf("%d", time.Now().Year())
				if len(parts) >= 2 {
					year = parts[1]
					if len(year) == 2 {
						year = "20" + year
					}
				}
				day := parts[0]
				if len(day) == 1 {
					day = "0" + day
				}
				return fmt.Sprintf("%s/%s/%s", day, num, year)
			}
		}
	}
	return s
}

func (s IngestionService) VerifySAT(ctx context.Context, a Actor, id string) (*rec.Document, error) {
	d, err := s.Repo.GetDocument(ctx, a.TenantID, id)
	if err != nil {
		return nil, err
	}
	if err := s.ensureBatchOpen(ctx, a.TenantID, d.BatchID); err != nil {
		return nil, err
	}
	if d.UUID == "" {
		return nil, shared.Validation("este comprobante no trae UUID de CFDI; no se puede consultar al SAT")
	}
	if !s.SATEnabled || s.SATVerify == nil {
		d.CFDIStatus = "sin_verificar"
		d.SATMessage = "Validación SAT apagada en desarrollo. Enciende SAT_VALIDATION_ENABLED=true cuando se necesite."
		_ = s.Repo.UpdateDocument(ctx, d)
		return d, nil
	}
	status, msg, err := s.SATVerify(ctx, d.UUID, d.IssuerRFC, d.ReceiverRFC, d.TotalCents)
	if err != nil {
		status, msg = "sin_verificar", "El SAT no respondió; queda sin verificar."
	}
	d.CFDIStatus = status
	d.SATMessage = msg
	now := time.Now()
	d.SATCheckedAt = &now
	if err := s.Repo.UpdateDocument(ctx, d); err != nil {
		return nil, err
	}
	s.audit(ctx, a, "cfdi_verificado_sat", fmt.Sprintf("%s consultó el CFDI %s en el SAT: %s.", a.Name, d.UUID, status))
	return d, nil
}
