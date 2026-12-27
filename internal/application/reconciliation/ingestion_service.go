package reconciliation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/xml"
	"errors"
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
	// Catalog: catálogos + revisión 69-B/EFOS del emisor contra la lista
	// importada por la empresa. Nil en pruebas: el estado EFOS queda
	// como venía (sin_verificar por defecto, nunca limpio inventado).
	Catalog *CatalogService
}

func (s IngestionService) audit(ctx context.Context, a Actor, action, summary string) {
	if s.Audit != nil {
		s.Audit(ctx, a.TenantID, a.ID, a.Name, action, summary)
	}
}

// extemporaneousReason explica los dos periodos; ejercicioAnterior es
// error (otro año fiscal), extemporáneo del mismo ejercicio es advertencia
// que exige aprobación del administrador (único que decide).
func extemporaneousReason(d *rec.Document, batch *rec.Batch) (reason string, ejercicioAnterior bool) {
	docY, docM, ok := rec.DocumentPeriod(*d)
	if !ok || batch == nil {
		return "", false
	}
	docLabel := rec.PeriodLabel(docY, docM)
	batchLabel := rec.PeriodLabel(batch.PeriodYear, batch.PeriodMonth)
	if docY < batch.PeriodYear {
		return fmt.Sprintf("El comprobante es de %s, de un ejercicio anterior al lote de %s: requiere aprobación del administrador antes de registrarlo en este lote.", docLabel, batchLabel), true
	}
	return fmt.Sprintf("El comprobante es de %s y se está procesando en el lote de %s: llegó extemporáneo y requiere aprobación del administrador.", docLabel, batchLabel), false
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
		return " Hallazgo: extemporáneo, aprobación pendiente del administrador."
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

// cfdiUUIDRe: formato estricto de folio fiscal. Un UUID inventado o
// truncado no identifica ningún CFDI y nunca habilita deducibilidad.
var cfdiUUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func validCFDIUUID(u string) bool { return cfdiUUIDRe.MatchString(strings.TrimSpace(u)) }

// cfdiTypeOf: manda el campo persistido CFDIType; el marcador en la
// descripción solo es respaldo para datos viejos sin columna.
var cfdiTypeMarkerRe = regexp.MustCompile(`\[CFDI tipo ([EPNT])\b`)

func cfdiTypeOf(d *rec.Document) string {
	if t := strings.ToUpper(strings.TrimSpace(d.CFDIType)); t != "" {
		return t
	}
	if m := cfdiTypeMarkerRe.FindStringSubmatch(d.Description); m != nil {
		return m[1]
	}
	return ""
}

func cfdiTypeIsExpense(d *rec.Document) bool {
	t := cfdiTypeOf(d)
	return t == "" || t == "I"
}

// conditionalUpdater: repo real con concurrencia optimista; los fakes
// de prueba sin el método caen al UpdateDocument de siempre.
type conditionalUpdater interface {
	UpdateDocumentIfUnchanged(ctx context.Context, d *rec.Document, expectedStatus, expectedApprovalStatus string, expectedTotalCents int64) error
}

// fundingLocker: repo real con candado advisory por fuente; los fakes
// de prueba sin el método siguen el camino de siempre.
type fundingLocker interface {
	LockFundingSources(ctx context.Context, tenantID string, sourceIDs []string) (func(), error)
}

// lockFunding serializa por fuente todo camino que consume fondos:
// la revisión de disponible (resolveFunding) y la escritura que consume
// quedan dentro del mismo candado, así dos aprobaciones simultáneas
// contra un anticipo de $1,000 no aprueban $600+$600. Sin candado
// (timeout/error) no se aprueba ni valida: fail-closed.
func (s IngestionService) lockFunding(ctx context.Context, tenantID string, sourceIDs ...string) (func(), error) {
	if repo, ok := s.Repo.(fundingLocker); ok {
		return repo.LockFundingSources(ctx, tenantID, sourceIDs)
	}
	return func() {}, nil
}

func (s IngestionService) updateDocumentGuarded(ctx context.Context, d *rec.Document, expectedStatus, expectedApprovalStatus string, expectedTotalCents int64) error {
	if repo, ok := s.Repo.(conditionalUpdater); ok {
		return repo.UpdateDocumentIfUnchanged(ctx, d, expectedStatus, expectedApprovalStatus, expectedTotalCents)
	}
	return s.Repo.UpdateDocument(ctx, d)
}

// cfdiReviewIssue: motivo por el que un CFDI no puede quedar validado
// sumando como gasto. "" = puede validar (aunque siga sin deducible
// hasta que el SAT/manual lo marque vigente).
func cfdiReviewIssue(d *rec.Document) string {
	isCFDI := d.Kind == "cfdi" || d.UUID != ""
	if !isCFDI {
		return ""
	}
	if reason := d.FiscalBlockReason(); reason != "" {
		return "CFDI en revisión fiscal: " + reason + "."
	}
	switch d.CFDIStatus {
	case "cancelado":
		return "CFDI cancelado ante el SAT: no comprueba el gasto, no suma en totales y no es deducible. Pide al proveedor que lo reexpida vigente."
	case "no_encontrado":
		return "El SAT no encontró este CFDI con esos datos: no suma como gasto deducible. Pide el XML correcto o refacturación y vuelve a verificar."
	}
	if t := cfdiTypeOf(d); t != "" && t != "I" {
		nombres := map[string]string{"E": "egreso (nota de crédito)", "P": "pago (complemento REP)", "N": "nómina", "T": "traslado"}
		return fmt.Sprintf("CFDI de %s: no es un gasto de compra y no suma como comprobante; requiere revisión para ligarlo a su CFDI relacionado o registrarlo donde corresponde, no como gasto deducible.", nombres[t])
	}
	if d.Kind == "cfdi" && d.UUID == "" {
		return "Comprobante marcado CFDI sin UUID (folio fiscal): sin timbre no se puede verificar ante el SAT ni deducir. Sube el XML timbrado o reclasifícalo."
	}
	if d.UUID != "" && !validCFDIUUID(d.UUID) {
		return "El UUID capturado no tiene formato válido de folio fiscal: no se puede verificar ante el SAT ni deducir. Corrige el UUID contra el XML timbrado."
	}
	// PDF/manual con UUID pero sin XML: la representación impresa no
	// prueba sello ni vigencia. Requiere revisión humana (admin) o el
	// XML; ya revisado y aprobado por admin no se vuelve a bloquear.
	if d.Kind == "factura" && d.UUID != "" && !(d.ApprovalStatus == "aprobado" && d.ApproverID != "") {
		return "Factura PDF/manual con UUID pero sin XML CFDI: requiere revisión contra el XML/SAT antes de validar; por el PDF solo no es deducible."
	}
	if d.Kind == "cfdi" && d.Origin == "manual" && !(d.ApprovalStatus == "aprobado" && d.ApproverID != "") {
		return "CFDI capturado a mano sin XML: requiere revisión contra el XML/SAT antes de validar; no es deducible hasta verificarlo vigente."
	}
	return ""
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
	cfdiIssue := s.applyAccounting(ctx, d)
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
	// aprobación ya dada por el administrador (ApproverID presente); editar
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
	if cfdiIssue != "" {
		// Cancelado/no encontrado/tipo E-P-N-T/PDF sin XML: no suma.
		// La aprobación automática por política se revoca; solo una
		// revisión humana posterior puede moverlo, y cancelado ni eso.
		if d.ApprovalStatus == "aprobado" && d.ApproverID == "" {
			d.ApprovalStatus, d.RequiresApproval = "pendiente", true
			d.ApprovalReason = cfdiIssue
		}
		d.Status = "requiere_revision"
		d.ReviewReason = cfdiIssue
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
	if d.Origin == "pdf" && d.Kind == "factura" && d.ExtractionStatus == "completada" && !(d.ApprovalStatus == "aprobado" && d.ApproverID != "") {
		d.Status = "requiere_revision"
		d.ReviewReason = "Factura PDF: la lectura automática nunca auto-valida. Confirma los datos contra el XML CFDI/SAT o el original."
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
// acreditable/no acreditable y política de aprobación. Devuelve el
// motivo de revisión CFDI ("" si puede validar como gasto).
//
// Regla dura: un CFDI solo es deducible y su IVA solo es acreditable
// cuando está verificado vigente (consulta SAT o revisión humana que
// lo marque vigente), con UUID válido y RFC receptor de la empresa.
// Estructura/sello presentes en el XML, un PDF o un UUID tecleado NO
// bastan: quedan sin_verificar, no deducibles, IVA no acreditable.
// Cancelado/no_encontrado además no suma (ver cfdiReviewIssue).
func (s IngestionService) applyAccounting(ctx context.Context, d *rec.Document) string {
	d.PaymentMethod = strings.ToUpper(strings.TrimSpace(d.PaymentMethod))
	d.UUID = strings.ToUpper(strings.TrimSpace(d.UUID))
	d.CFDIStatus = strings.ToLower(strings.TrimSpace(d.CFDIStatus))
	isCFDI := d.Kind == "cfdi" || d.UUID != ""
	if isCFDI {
		// "desconocido" legado y vacío se persisten como sin_verificar:
		// es el estado real y bloquea deducibilidad hasta verificar.
		if d.CFDIStatus == "" || d.CFDIStatus == "desconocido" {
			d.CFDIStatus = "sin_verificar"
		}
	} else if d.CFDIStatus == "" {
		d.CFDIStatus = "no_aplica"
	}
	d.MissingComplement = d.PaymentMethod == "PPD" && !d.HasPaymentComplement
	// Revisión 69-B/EFOS del emisor contra la lista importada por la
	// empresa (fail-closed: sin lista vigente = sin_verificar).
	if isCFDI && s.Catalog != nil && rec.NormalizeRFC(d.IssuerRFC) != "" {
		status, message := s.Catalog.CheckEFOS(ctx, d.TenantID, d.IssuerRFC)
		d.EFOSStatus, d.EFOSMessage = status, message
		now := time.Now()
		d.EFOSCheckedAt = &now
	}
	d.CFDISealStatus = rec.NormalizeSealStatus(d.CFDISealStatus)
	d.EFOSStatus = rec.NormalizeEFOSStatus(d.EFOSStatus)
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
	}
	efosRequired := s.Catalog != nil && s.Catalog.EFOSRequired
	eligible := isCFDI && cfdiTypeIsExpense(d) && validCFDIUUID(d.UUID) &&
		d.CFDIStatus == "vigente" && mismatch == "" &&
		tenantRFC != "" && d.ReceiverRFC == tenantRFC &&
		d.CFDISealStatus != rec.SealInvalido &&
		d.EFOSStatus != rec.EFOSDefinitivo && d.EFOSStatus != rec.EFOSPresunto &&
		(!efosRequired || d.EFOSStatus == rec.EFOSNoListado)
	if isCFDI {
		if !eligible {
			// Ni siquiera una captura manual de deducible=true sobrevive
			// sin vigencia verificada.
			f := false
			d.Deductible = &f
			switch {
			case d.FiscalBlockReason() != "":
				d.DeductibleReason = "No deducible: " + d.FiscalBlockReason() + "."
			case efosRequired && d.EFOSStatus != rec.EFOSNoListado:
				d.DeductibleReason = "CFDI sin revisión 69-B limpia y vigente (estado: " + d.EFOSStatus + "): no deducible hasta importar la lista 69-B oficial y revisar al emisor."
			case mismatch != "":
				d.DeductibleReason = mismatch
			case d.CFDIStatus == "cancelado":
				d.DeductibleReason = "CFDI cancelado ante el SAT: no deducible."
			case d.CFDIStatus == "no_encontrado":
				d.DeductibleReason = "CFDI no encontrado ante el SAT: no deducible."
			case !cfdiTypeIsExpense(d):
				d.DeductibleReason = "CFDI de egreso/pago/nómina/traslado: no es gasto deducible de compra."
			case !validCFDIUUID(d.UUID):
				d.DeductibleReason = "Sin UUID válido de CFDI timbrado: no deducible."
			case d.CFDIStatus != "vigente":
				d.DeductibleReason = "CFDI sin verificar ante el SAT (estado: " + d.CFDIStatus + "): no deducible hasta confirmarlo vigente. La estructura/sello del XML o el PDF no sustituyen la verificación."
			default:
				d.DeductibleReason = "No se confirmó que el RFC receptor sea el de la empresa: no deducible hasta confirmarlo."
			}
		} else if d.Deductible == nil {
			v := true
			d.Deductible = &v
			d.DeductibleReason = "CFDI verificado vigente, con UUID válido y RFC receptor de la empresa; el contador confirma la deducibilidad del concepto."
		}
	} else if d.Deductible == nil {
		f := false
		d.Deductible = &f
		if d.DeductibleReason == "" {
			d.DeductibleReason = "Sin CFDI: no deducible por defecto. Pide factura CFDI a nombre de la empresa para deducirlo."
		}
	}
	// Desglose IVA/IEPS: manda lo leído/capturado (IVACents/IEPSCents).
	// Solo si falta, se deriva de la base IVA ya repartida en
	// acreditable/por acreditar/no (legado) y el resto de TaxCents es
	// IEPS, nunca IVA. Una lectura nueva sin desglose (procedencia IA
	// que solo vio impuestos totales) queda sin desglose: nada acredita
	// hasta corregirlo contra el original.
	if d.IVACents == 0 && d.IEPSCents == 0 {
		ivaBase := d.CreditableIVACents + d.NonCreditableIVACents + d.PendingCreditableIVACents
		if ivaBase == 0 && d.TaxCents > 0 && d.Origin != "cfdi" && d.ExtractionProvenance == "" {
			ivaBase = d.TaxCents
		}
		if ivaBase > 0 {
			d.IVACents = ivaBase
			if d.TaxCents > ivaBase {
				d.IEPSCents = d.TaxCents - ivaBase
			}
		}
	}
	if d.PaymentComplementUUID != "" {
		d.HasPaymentComplement = true
	}
	// Una sola regla de servidor: PUE deducible acredita, PPD sin REP
	// queda por acreditar, cancelado/no encontrado/tipo no-I/no
	// deducible no acredita, IEPS nunca acredita.
	d.ApplyServerTaxRules()
	d.MissingComplement = d.PaymentMethod == "PPD" && !d.HasPaymentComplement
	if d.ApprovalStatus == "" {
		d.RequiresApproval = rec.RequiresApprovalByPolicy(d.TotalCents, limit)
		if d.RequiresApproval {
			d.ApprovalStatus = "pendiente"
			if d.ApprovalReason == "" {
				d.ApprovalReason = fmt.Sprintf("Supera el límite de aprobación de %s; lo aprueba el administrador, no quien lo capturó.", shared.Cents(limit))
			}
		} else {
			d.ApprovalStatus = "aprobado"
			if d.ApprovalReason == "" {
				d.ApprovalReason = "Aprobado por política: dentro del límite de la empresa."
			}
		}
	}
	if mismatch != "" {
		return mismatch
	}
	return cfdiReviewIssue(d)
}

// ApproveDocument: solo el administrador aprueba o rechaza (responsable
// de la decisión; contador/aprobador no deciden), con motivo obligatorio
// al aprobar y al rechazar, y nadie aprueba lo suyo: si el administrador
// lo capturó, decide otro administrador.
func (s IngestionService) ApproveDocument(ctx context.Context, a Actor, id, decision, reason string) (*rec.Document, error) {
	if err := requireAdminDecision(a, "aprobar o rechazar gastos"); err != nil {
		return nil, err
	}
	d, err := s.Repo.GetDocument(ctx, a.TenantID, id)
	if err != nil {
		return nil, err
	}
	// Lote/periodo cerrado manda antes que decisión y motivo, también
	// para callers directos del servicio (Postman no pasa por handler).
	if err := s.ensureBatchOpen(ctx, a.TenantID, d.BatchID); err != nil {
		return nil, err
	}
	// Candado por fuente antes de revisar fondos y decidir: al despertar
	// se re-lee el comprobante, porque otra aprobación pudo consumir el
	// disponible mientras se esperaba.
	batch0, _ := s.Repo.GetBatch(ctx, a.TenantID, d.BatchID)
	lockIDs := []string{d.FundingSourceID}
	if batch0 != nil {
		lockIDs = append(lockIDs, batch0.FundingSourceID)
	}
	release, err := s.lockFunding(ctx, a.TenantID, lockIDs...)
	if err != nil {
		return nil, err
	}
	defer release()
	fresh, err := s.Repo.GetDocument(ctx, a.TenantID, id)
	if err != nil {
		return nil, err
	}
	if fresh.FundingSourceID != "" && fresh.FundingSourceID != d.FundingSourceID &&
		(batch0 == nil || fresh.FundingSourceID != batch0.FundingSourceID) {
		return nil, shared.Conflict("el comprobante cambió de origen del dinero mientras lo decidías; recarga la pantalla y revisa el dato actual")
	}
	d = fresh
	if err := s.ensureBatchOpen(ctx, a.TenantID, d.BatchID); err != nil {
		return nil, err
	}
	decision = strings.ToLower(strings.TrimSpace(decision))
	if decision != "aprobado" && decision != "rechazado" {
		return nil, shared.Validation("la decisión debe ser aprobado o rechazado")
	}
	if strings.TrimSpace(reason) == "" {
		return nil, shared.Validation("escribe el motivo de la decisión: es obligatorio al aprobar y al rechazar, y queda en auditoría")
	}
	expectedStatus, expectedApproval, expectedTotal := d.Status, d.ApprovalStatus, d.TotalCents
	if d.CreatedBy != "" && d.CreatedBy == a.ID {
		return nil, shared.Validation("no puedes aprobar un gasto que tú mismo capturaste; lo decide otro administrador")
	}
	// Extemporáneo se recalcula contra el lote, no se confía solo en la
	// bandera guardada.
	batch, _ := s.Repo.GetBatch(ctx, a.TenantID, d.BatchID)
	extemp := d.Extemporaneous || rec.IsExtemporaneous(*d, batch)
	if decision == "rechazado" && d.Status == "conciliado" {
		return nil, shared.Conflict("ese comprobante ya está conciliado; deshaz la conciliación antes de rechazarlo")
	}
	if decision == "aprobado" {
		// Aprobar no resucita un CFDI cancelado/no encontrado ni
		// convierte un egreso/pago/nómina/traslado en gasto.
		if d.CFDIStatus == "cancelado" || d.CFDIStatus == "no_encontrado" {
			return nil, shared.Validation("este CFDI está " + d.CFDIStatus + " ante el SAT: no se puede aprobar como gasto; pide reexpedición/refacturación o recházalo con motivo")
		}
		if t := cfdiTypeOf(d); t != "" && t != "I" {
			return nil, shared.Validation("este CFDI es de tipo " + t + " (egreso/pago/nómina/traslado): no se aprueba como gasto de compra; lígalo a su relacionado o recházalo con motivo")
		}
		if (d.Kind == "cfdi" || d.UUID != "") && !validCFDIUUID(d.UUID) {
			return nil, shared.Validation("este comprobante no trae UUID válido de CFDI timbrado: no se puede aprobar como CFDI; corrige el UUID contra el XML o reclasifícalo")
		}
		if reason := d.FiscalBlockReason(); reason != "" {
			return nil, shared.Validation("no se puede aprobar como gasto: " + reason + "; recházalo con motivo o pide la reexpedición")
		}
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
	if decision == "aprobado" && d.Status == "requiere_revision" &&
		((extemp && (strings.Contains(d.ReviewReason, "extemporáneo") || strings.Contains(d.ReviewReason, "ejercicio anterior"))) ||
			strings.Contains(d.ReviewReason, "Factura PDF") ||
			strings.Contains(d.ReviewReason, "sin XML CFDI") ||
			strings.Contains(d.ReviewReason, "capturado a mano sin XML")) {
		// Revisión humana del administrador ya hecha: el gasto valida,
		// pero sigue no deducible hasta verificar el CFDI vigente.
		d.Status = "validado"
		d.ReviewReason = ""
		if d.Kind == "cfdi" || d.UUID != "" {
			f := false
			if d.CFDIStatus != "vigente" {
				d.Deductible = &f
				d.ApplyServerTaxRules() // sin vigencia: nada acredita ni queda por acreditar
			}
		}
	}
	if decision == "rechazado" && d.Status != "duplicado" {
		d.Status = "requiere_revision"
		d.ReviewReason = "Rechazado por " + a.Name + ": " + strings.TrimSpace(reason)
	}
	d.Extemporaneous = extemp
	d.Findings = rec.EvaluateFindings(*d, batch, time.Now())
	if err := s.updateDocumentGuarded(ctx, d, expectedStatus, expectedApproval, expectedTotal); err != nil {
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
	// Topes y limpieza también en captura manual/edición: un campo enorme
	// o con CRLF/controles no entra a base, pantalla, CSV ni auditoría.
	d.IssuerName = shared.CleanText(d.IssuerName, 200)
	d.Folio = shared.CleanText(d.Folio, 64)
	d.Description = shared.CleanText(d.Description, 1000)
	d.Category = shared.CleanText(d.Category, 100)
	d.AccountingAccount = shared.CleanText(d.AccountingAccount, 32)
	d.CostCenter = shared.CleanText(d.CostCenter, 64)
	d.ResponsibleName = shared.CleanText(d.ResponsibleName, 120)
	if d.IssuerRFC != "" && !rec.ValidRFC(d.IssuerRFC) {
		return shared.Validation("el RFC del emisor no tiene un formato válido")
	}
	if d.ReceiverRFC != "" && !rec.ValidRFC(d.ReceiverRFC) {
		return shared.Validation("el RFC del receptor no tiene un formato válido")
	}
	if d.UUID != "" && !validCFDIUUID(d.UUID) {
		return shared.Validation("el UUID del CFDI no tiene formato válido de folio fiscal")
	}
	if d.IssuedAt != nil && *d.IssuedAt != "" {
		if _, err := time.Parse("2006-01-02", *d.IssuedAt); err != nil {
			return shared.Validation("la fecha del comprobante debe ser AAAA-MM-DD")
		}
	}
	if !rec.ValidCFDIStatus(d.CFDIStatus) {
		return shared.Validation("el estado CFDI debe ser vigente, cancelado, sin_verificar, no_encontrado, desconocido o no_aplica")
	}
	if d.PaymentMethod != "" && d.PaymentMethod != "PUE" && d.PaymentMethod != "PPD" {
		return shared.Validation("el método de pago debe ser PUE o PPD")
	}
	if d.PaymentForm != "" && !regexp.MustCompile(`^[0-9]{2}$`).MatchString(d.PaymentForm) {
		return shared.Validation("la forma de pago debe ser el código SAT de dos dígitos")
	}
	if d.CFDIUse != "" && !regexp.MustCompile(`^[A-Z]{1,2}[0-9]{2}$`).MatchString(strings.ToUpper(d.CFDIUse)) {
		return shared.Validation("el uso CFDI debe ser el código SAT (por ejemplo G03)")
	}
	if d.Currency != "" && !regexp.MustCompile(`^[A-Z]{3}$`).MatchString(strings.ToUpper(d.Currency)) {
		return shared.Validation("la moneda debe ser el código de tres letras (por ejemplo MXN)")
	}
	if d.TotalCents < 0 || d.SubtotalCents < 0 || d.TaxCents < 0 || d.DiscountCents < 0 || d.RetentionISRCents < 0 || d.RetentionIVACents < 0 || d.CreditableIVACents < 0 || d.NonCreditableIVACents < 0 || d.PendingCreditableIVACents < 0 || d.IVACents < 0 || d.IEPSCents < 0 {
		return shared.Validation("los montos del comprobante no pueden ser negativos")
	}
	if (d.IVACents > 0 || d.IEPSCents > 0) && d.IVACents+d.IEPSCents != d.TaxCents {
		return shared.Validation("el desglose IVA + IEPS debe sumar el total de impuestos del comprobante; corrige el desglose contra el original")
	}
	switch strings.ToUpper(strings.TrimSpace(d.CFDIType)) {
	case "", "I", "E", "P", "N", "T":
	default:
		return shared.Validation("el tipo de CFDI debe ser I, E, P, N o T")
	}
	if d.PaymentComplementUUID != "" && !validCFDIUUID(d.PaymentComplementUUID) {
		return shared.Validation("el UUID del complemento de pago no tiene formato válido de folio fiscal")
	}
	return nil
}

// EnsureBatchOpen expone el candado lote+periodo para que el handler lo
// aplique antes de pedir motivo/validar la decisión: en un periodo
// cerrado la respuesta es el conflicto de cierre, no un 422 previo.
func (s IngestionService) EnsureBatchOpen(ctx context.Context, tenantID, batchID string) error {
	return s.ensureBatchOpen(ctx, tenantID, batchID)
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

// findExistingBySHA / findExistingByUUID: idempotencia sin asiento
// nuevo. ErrNotFound = no existe; otro error se devuelve (fallar
// cerrado antes de OCR/guardar, nunca duplicar por un error de lectura).
// El recover protege repos de prueba incompletos (interfaz embebida nil).
func (s IngestionService) findExistingBySHA(ctx context.Context, tenantID, sha string) (doc *rec.Document, err error) {
	defer func() {
		if recover() != nil {
			doc, err = nil, nil
		}
	}()
	doc, err = s.Repo.FindBySHA256(ctx, tenantID, sha)
	if errors.Is(err, shared.ErrNotFound) {
		return nil, nil
	}
	return doc, err
}

func (s IngestionService) findExistingByUUID(ctx context.Context, tenantID, uuid, excludeID string) (doc *rec.Document, err error) {
	if !validCFDIUUID(uuid) {
		return nil, nil
	}
	defer func() {
		if recover() != nil {
			doc, err = nil, nil
		}
	}()
	// FindDuplicateContent con UUID busca solo por UUID en el tenant.
	doc, err = s.Repo.FindDuplicateContent(ctx, &rec.Document{TenantID: tenantID, ID: excludeID, UUID: strings.ToUpper(strings.TrimSpace(uuid))})
	if errors.Is(err, shared.ErrNotFound) {
		return nil, nil
	}
	return doc, err
}

// linkPaymentComplement: al registrar un REP tipo P, liga cada PPD
// relacionado de la misma empresa: marca complemento, guarda su UUID
// y el IVA por acreditar pasa a acreditable solo si el PPD ya era
// deducible vigente (ApplyServerTaxRules manda; si no, sigue sin
// acreditar). Si el lote del PPD está cerrado no se finge el
// acreditamiento: queda por acreditar y se audita el motivo.
func (s IngestionService) linkPaymentComplement(ctx context.Context, a Actor, rep *rec.Document) {
	if rep == nil || cfdiTypeOf(rep) != "P" || !validCFDIUUID(rep.UUID) {
		return
	}
	for _, related := range rep.RelatedUUIDs {
		doc, err := s.findExistingByUUID(ctx, a.TenantID, related, rep.ID)
		if err != nil || doc == nil || doc.PaymentComplementUUID != "" {
			continue
		}
		if doc.PaymentMethod != "PPD" && !doc.MissingComplement {
			continue
		}
		if err := s.ensureBatchOpen(ctx, a.TenantID, doc.BatchID); err != nil {
			s.audit(ctx, a, "rep_no_ligado", fmt.Sprintf("El complemento de pago %s no se ligó al CFDI PPD %s porque su lote/periodo está cerrado; su IVA sigue por acreditar hasta resolverlo con un reverso o lote complementario.", rep.UUID, doc.UUID))
			continue
		}
		expectedStatus, expectedApproval, expectedTotal := doc.Status, doc.ApprovalStatus, doc.TotalCents
		doc.HasPaymentComplement = true
		doc.PaymentComplementUUID = strings.ToUpper(strings.TrimSpace(rep.UUID))
		doc.MissingComplement = false
		doc.ApplyServerTaxRules()
		if err := s.updateDocumentGuarded(ctx, doc, expectedStatus, expectedApproval, expectedTotal); err != nil {
			s.audit(ctx, a, "rep_no_ligado", fmt.Sprintf("El complemento de pago %s no se pudo ligar al CFDI PPD %s (%s); su IVA sigue por acreditar.", rep.UUID, doc.UUID, err.Error()))
			continue
		}
		s.audit(ctx, a, "rep_ligado", fmt.Sprintf("%s registró el complemento de pago %s y quedó ligado al CFDI PPD %s; IVA acreditable %s, por acreditar %s.", a.Name, rep.UUID, doc.UUID, shared.Cents(doc.CreditableIVACents), shared.Cents(doc.PendingCreditableIVACents)))
	}
}

// findPaymentComplementFor: REP ya registrado que relaciona este UUID
// (el PPD llegó después del complemento). Sin REP, nil.
func (s IngestionService) findPaymentComplementFor(ctx context.Context, tenantID, uuid string) (rep *rec.Document) {
	if !validCFDIUUID(uuid) || s.Repo == nil {
		return nil
	}
	defer func() {
		if recover() != nil {
			rep = nil
		}
	}()
	docs, err := s.Repo.ListDocuments(ctx, tenantID, "", "", "")
	if err != nil {
		return nil
	}
	for i := range docs {
		if cfdiTypeOf(&docs[i]) != "P" {
			continue
		}
		for _, related := range docs[i].RelatedUUIDs {
			if strings.EqualFold(strings.TrimSpace(related), strings.TrimSpace(uuid)) {
				return &docs[i]
			}
		}
	}
	return nil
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
	d.TenantID = a.TenantID
	// Idempotencia CFDI manual: mismo UUID en la empresa devuelve el
	// comprobante ya registrado, sin segundo asiento.
	if existing, ferr := s.findExistingByUUID(ctx, a.TenantID, d.UUID, ""); ferr != nil {
		return nil, ferr
	} else if existing != nil {
		s.audit(ctx, a, "comprobante_idempotente", fmt.Sprintf("%s volvió a capturar el CFDI %s; ya estaba registrado y no se creó otro asiento.", a.Name, existing.UUID))
		return existing, nil
	}
	d.ID = security.NewID()
	d.CreatedBy = a.ID
	if d.Origin == "" {
		d.Origin = "manual"
	}
	if d.ResponsibleName == "" {
		d.ResponsibleName = a.Name
	}
	d.ExtractionStatus = "no_aplica"
	if d.ExtractionProvenance == "" {
		d.ExtractionProvenance = "manual"
	}
	if d.IVACents == 0 && d.IEPSCents == 0 && d.TaxCents > 0 {
		// Captura manual sin desglose: el campo capturado es IVA
		// (la pantalla lo separa en IVA e IEPS; cliente viejo manda tax).
		d.IVACents = d.TaxCents
	}
	if d.ExtractionRawSnapshot == "" {
		d.ExtractionRawSnapshot = fmt.Sprintf("subtotal=%d iva=%d ieps=%d impuestos=%d descuento=%d ret_isr=%d ret_iva=%d total=%d uuid=%s folio=%s (centavos, tal como se capturaron)", d.SubtotalCents, d.IVACents, d.IEPSCents, d.TaxCents, d.DiscountCents, d.RetentionISRCents, d.RetentionIVACents, d.TotalCents, d.UUID, d.Folio)
	}
	if d.PaymentMethod == "PPD" && d.PaymentComplementUUID == "" {
		if rep := s.findPaymentComplementFor(ctx, a.TenantID, d.UUID); rep != nil {
			d.HasPaymentComplement = true
			d.PaymentComplementUUID = rep.UUID
		}
	}
	batch, err := s.Repo.GetBatch(ctx, a.TenantID, d.BatchID)
	if err != nil {
		return nil, err
	}
	srcID := d.FundingSourceID
	if srcID == "" {
		srcID = batch.FundingSourceID
	}
	release, err := s.lockFunding(ctx, a.TenantID, srcID)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := s.ensureBatchOpen(ctx, a.TenantID, d.BatchID); err != nil {
		return nil, err
	}
	s.applyProviderDefaults(ctx, d)
	if err := s.finalize(ctx, d, false, ""); err != nil {
		return nil, err
	}
	if err := s.Repo.CreateDocument(ctx, d); err != nil {
		return nil, err
	}
	s.linkPaymentComplement(ctx, a, d)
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
	if existing.MatchedCents > 0 && d.TotalCents != existing.TotalCents {
		return nil, shared.Conflict("ese comprobante ya tiene monto asignado en conciliación; deshaz sus asignaciones antes de cambiar su total")
	}
	if err := s.ensureBatchOpen(ctx, a.TenantID, existing.BatchID); err != nil {
		return nil, err
	}
	if d.CFDIStatus != "" && d.CFDIStatus != existing.CFDIStatus && a.Role == "digitalizador" {
		return nil, shared.Validation("el estado del CFDI (vigente/cancelado) solo lo cambia contador o administrador")
	}
	// Candado de la fuente actual y de la nueva (si cambia el origen):
	// editar el total o la fuente consume/liberan fondos y no puede
	// cruzarse con otra aprobación contra la misma fuente.
	release, err := s.lockFunding(ctx, a.TenantID, existing.FundingSourceID, d.FundingSourceID)
	if err != nil {
		return nil, err
	}
	defer release()
	fresh, err := s.Repo.GetDocument(ctx, a.TenantID, d.ID)
	if err != nil {
		return nil, err
	}
	if fresh.Status != existing.Status || fresh.ApprovalStatus != existing.ApprovalStatus ||
		fresh.TotalCents != existing.TotalCents || fresh.FundingSourceID != existing.FundingSourceID ||
		fresh.BatchID != existing.BatchID {
		return nil, shared.Conflict("el comprobante cambió mientras lo editabas; recarga la pantalla y revisa el dato actual antes de guardar")
	}
	existing = fresh
	if err := s.ensureBatchOpen(ctx, a.TenantID, existing.BatchID); err != nil {
		return nil, err
	}
	d.TenantID = a.TenantID
	d.BatchID = existing.BatchID
	// Custodia y verificación no se pierden editando datos.
	if d.Origin == "" {
		d.Origin = existing.Origin
	}
	d.FileName, d.Mime, d.SizeBytes = existing.FileName, existing.Mime, existing.SizeBytes
	d.SHA256, d.StoragePath, d.HasOriginal = existing.SHA256, existing.StoragePath, existing.HasOriginal
	if d.SATCheckedAt == nil {
		d.SATCheckedAt, d.SATMessage = existing.SATCheckedAt, existing.SATMessage
	}
	if d.UUID == "" {
		d.UUID = existing.UUID
	}
	// Si el UUID cambió, la vigencia anterior ya no aplica.
	if !strings.EqualFold(strings.TrimSpace(d.UUID), strings.TrimSpace(existing.UUID)) && d.CFDIStatus == existing.CFDIStatus {
		d.CFDIStatus, d.SATCheckedAt, d.SATMessage = "sin_verificar", nil, "UUID corregido: falta verificar el nuevo folio ante el SAT."
	}
	if d.FundingSourceID == "" {
		d.FundingSourceID = existing.FundingSourceID
	}
	// Evidencia de lectura y complemento: editar datos no los reescribe.
	// La corrección queda en auditoría; la foto cruda original se conserva.
	if d.CFDIType == "" {
		d.CFDIType = existing.CFDIType
	}
	// Sello/EFOS los decide el servidor (XML y lista 69-B), nunca el
	// cliente: una edición de datos no los borra ni los inventa. Si
	// cambia el RFC emisor, la revisión 69-B anterior ya no aplica.
	d.CFDISealStatus, d.CFDISealMessage = existing.CFDISealStatus, existing.CFDISealMessage
	if rec.NormalizeRFC(d.IssuerRFC) == rec.NormalizeRFC(existing.IssuerRFC) {
		d.EFOSStatus, d.EFOSMessage, d.EFOSCheckedAt = existing.EFOSStatus, existing.EFOSMessage, existing.EFOSCheckedAt
	} else {
		d.EFOSStatus, d.EFOSMessage, d.EFOSCheckedAt = rec.EFOSSinVerificar, "RFC emisor corregido: falta revisar el nuevo emisor en la lista 69-B.", nil
	}
	if d.CFDIRelationType == "" {
		d.CFDIRelationType = existing.CFDIRelationType
	}
	if len(d.RelatedUUIDs) == 0 {
		d.RelatedUUIDs = existing.RelatedUUIDs
	}
	if d.ExtractionProvenance == "" {
		d.ExtractionProvenance = existing.ExtractionProvenance
	}
	if d.ExtractionRawSnapshot == "" {
		d.ExtractionRawSnapshot = existing.ExtractionRawSnapshot
	}
	if d.PaymentComplementUUID == "" {
		d.PaymentComplementUUID = existing.PaymentComplementUUID
	}
	if existing.HasPaymentComplement {
		d.HasPaymentComplement = true
	}
	if d.IVACents == 0 && d.IEPSCents == 0 && d.TaxCents == existing.TaxCents {
		d.IVACents, d.IEPSCents = existing.IVACents, existing.IEPSCents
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
	if err := s.updateDocumentGuarded(ctx, d, existing.Status, existing.ApprovalStatus, existing.TotalCents); err != nil {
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
			if err := s.updateDocumentGuarded(ctx, &kept, existing.Status, existing.ApprovalStatus, existing.TotalCents); err != nil {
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
	if extracted.TotalCents <= 0 {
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

	// El UUID releído no puede pertenecer a otro comprobante.
	if dup, ferr := s.findExistingByUUID(ctx, a.TenantID, extracted.UUID, existing.ID); ferr != nil {
		return nil, ferr
	} else if dup != nil {
		return fail("La relectura trajo un UUID que ya está registrado en otro comprobante; no se tocó este comprobante. Revisa si es el mismo CFDI subido dos veces.")
	}
	updated := *existing
	category, description := existing.Category, existing.Description
	applyExtracted(&updated, extracted)
	updated.Category = category
	updated.AccountingAccount, updated.CostCenter = existing.AccountingAccount, existing.CostCenter
	// Deducible/IVA se recalculan en finalize con la lectura nueva y el
	// estado SAT vigente; no se hereda un acreditable de montos viejos.
	// applyExtracted ya dejó la base IVA (IVACents) en no acreditable.
	updated.Deductible, updated.DeductibleReason = nil, ""
	updated.ResponsibleName, updated.ApprovalStatus, updated.RequiresApproval = existing.ResponsibleName, existing.ApprovalStatus, existing.RequiresApproval
	updated.ApproverID, updated.ApproverName, updated.ApprovedAt, updated.ApprovalReason = existing.ApproverID, existing.ApproverName, existing.ApprovedAt, existing.ApprovalReason
	if (existing.CFDIStatus == "vigente" || existing.CFDIStatus == "cancelado" || existing.CFDIStatus == "no_encontrado") &&
		strings.EqualFold(strings.TrimSpace(existing.UUID), strings.TrimSpace(extracted.UUID)) {
		updated.CFDIStatus = existing.CFDIStatus
	} else if updated.Kind == "cfdi" || updated.UUID != "" {
		updated.CFDIStatus = "sin_verificar"
		updated.SATCheckedAt, updated.SATMessage = nil, "Falta verificar este CFDI ante el SAT; sin vigencia confirmada no es deducible."
	}
	if updated.Description == "" {
		updated.Description = description
	}
	updated.ExtractionStatus = "completada"
	updated.DuplicateOf = nil
	if err := ValidateDocumentFields(&updated); err != nil {
		return fail("La lectura automática trajo datos no válidos (" + err.Error() + "); el comprobante quedó como estaba, captura los datos a mano.")
	}
	// La relectura puede cambiar el total y validar: consume fondos,
	// así que finalize+escritura van dentro del candado de la fuente.
	release, err := s.lockFunding(ctx, a.TenantID, existing.FundingSourceID, updated.FundingSourceID)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := s.ensureBatchOpen(ctx, a.TenantID, existing.BatchID); err != nil {
		return nil, err
	}
	if err := s.finalize(ctx, &updated, extracted.Pending, extracted.Reason); err != nil {
		return nil, err
	}
	if err := s.updateDocumentGuarded(ctx, &updated, existing.Status, existing.ApprovalStatus, existing.TotalCents); err != nil {
		return nil, err
	}
	s.linkPaymentComplement(ctx, a, &updated)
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
	// Existing: idempotencia (mismo SHA-256 o mismo UUID CFDI). Document
	// es el comprobante ya registrado; no se creó otro asiento y el
	// handler lo reporta como duplicado, no como documento nuevo.
	Existing bool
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
		doc, existing, err := s.uploadOne(ctx, a, batchID, fundingSourceID, files[i])
		return UploadResult{Document: doc, Existing: existing, Err: err}
	})
	extemp, duplicados := 0, 0
	for _, r := range results {
		if r.Document == nil {
			continue
		}
		if r.Document.Extemporaneous && !r.Existing {
			extemp++
		}
		if r.Existing || r.Document.Status == "duplicado" {
			duplicados++
		}
	}
	if extemp > 0 || duplicados > 0 {
		s.audit(ctx, a, "comprobantes_hallazgos", fmt.Sprintf("%s subió %d archivo(s): %d extemporáneo(s) y %d duplicado(s) requieren atención.", a.Name, len(files), extemp, duplicados))
	}
	return results, nil
}

func (s IngestionService) uploadOne(ctx context.Context, a Actor, batchID, fundingSourceID string, f UploadFile) (*rec.Document, bool, error) {
	ext := strings.ToLower(filepath.Ext(f.Name))
	mime, ok := allowedExt[ext]
	if !ok {
		return nil, false, shared.Validation(fmt.Sprintf("el archivo %s no es de un tipo permitido (XML, PDF, JPG, PNG, WEBP o HEIC)", f.Name))
	}
	if len(f.Data) == 0 {
		return nil, false, shared.Validation(fmt.Sprintf("el archivo %s está vacío", f.Name))
	}
	if len(f.Data) > 15<<20 {
		return nil, false, shared.Validation(fmt.Sprintf("el archivo %s supera el límite de 15 MB", f.Name))
	}
	if !magicMatches(ext, f.Data) {
		return nil, false, shared.Validation(fmt.Sprintf("el archivo %s no coincide con su extensión %s; parece otro tipo de archivo renombrado", f.Name, ext))
	}
	sum := sha256.Sum256(f.Data)
	sha := hex.EncodeToString(sum[:])
	// Idempotencia por contenido ANTES de OCR/guardar/asiento: re-subir
	// el mismo archivo devuelve el comprobante ya registrado.
	if existing, err := s.findExistingBySHA(ctx, a.TenantID, sha); err != nil {
		return nil, false, err
	} else if existing != nil {
		s.audit(ctx, a, "comprobante_idempotente", fmt.Sprintf("%s volvió a subir %s; ya estaba registrado (mismo contenido) y no se creó otro asiento.", a.Name, f.Name))
		return existing, true, nil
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
			// Idempotencia por UUID antes de guardar/asiento: el mismo
			// CFDI re-exportado (otro SHA) no crea segundo gasto.
			if existing, ferr := s.findExistingByUUID(ctx, a.TenantID, ext2.UUID, ""); ferr != nil {
				return nil, false, ferr
			} else if existing != nil {
				s.audit(ctx, a, "comprobante_idempotente", fmt.Sprintf("%s volvió a subir el CFDI %s; ya estaba registrado y no se creó otro asiento.", a.Name, existing.UUID))
				return existing, true, nil
			}
			applyExtracted(d, ext2)
			d.ExtractionStatus = "completada"
			pending, pendingReason = ext2.Pending, ext2.Reason
		}
	} else {
		var ext2 *ports.Extracted
		var err error
		if s.Extractor != nil {
			ext2, err = s.Extractor.Extract(ctx, f.Name, mime, f.Data)
		}
		if err != nil || ext2 == nil {
			ext2 = &ports.Extracted{Kind: "ticket", Currency: "MXN", Pending: true, Reason: "No se pudo leer automáticamente; captura los datos del comprobante."}
		}
		// PDF/foto de un CFDI ya registrado por XML: no duplicar asiento.
		if existing, ferr := s.findExistingByUUID(ctx, a.TenantID, ext2.UUID, ""); ferr != nil {
			return nil, false, ferr
		} else if existing != nil {
			s.audit(ctx, a, "comprobante_idempotente", fmt.Sprintf("%s subió %s con el UUID %s ya registrado; no se creó otro asiento.", a.Name, f.Name, existing.UUID))
			return existing, true, nil
		}
		applyExtracted(d, ext2)
		pending = ext2.Pending
		pendingReason = ext2.Reason
		if pending {
			d.ExtractionStatus = "pendiente"
		} else {
			d.ExtractionStatus = "completada"
		}
		// Archivo legible pero sin señales de comprobante (ej. carta PDF):
		// no se inventan datos; queda en revisión con motivo claro.
		if d.TotalCents <= 0 && d.IssuerName == "" && d.IssuerRFC == "" && d.UUID == "" && d.Folio == "" && d.IssuedAt == nil {
			pending = true
			pendingReason = "El archivo no parece una factura ni un ticket (no se detectaron total, fecha, emisor, RFC, folio ni UUID). Confirma si corresponde o captura los datos a mano."
			d.ExtractionStatus = "pendiente"
			d.Kind = "ticket"
		}
	}
	if d.PaymentMethod == "PPD" && d.PaymentComplementUUID == "" {
		if rep := s.findPaymentComplementFor(ctx, a.TenantID, d.UUID); rep != nil {
			d.HasPaymentComplement = true
			d.PaymentComplementUUID = rep.UUID
		}
	}
	path, err := s.Storage.Save(ctx, a.TenantID, batchID, d.ID, f.Name, f.Data)
	if err != nil {
		return nil, false, err
	}
	d.StoragePath = path
	d.HasOriginal = true
	// Subir y validar consume fondos: candado de la fuente entre la
	// revisión de disponible y el INSERT. Se suelta antes de consultar
	// el SAT (red) para no bloquear aprobaciones mientras responde.
	batch, berr := s.Repo.GetBatch(ctx, a.TenantID, batchID)
	if berr != nil {
		_ = s.Storage.Delete(ctx, path)
		return nil, false, berr
	}
	srcID := d.FundingSourceID
	if srcID == "" {
		srcID = batch.FundingSourceID
	}
	release, lerr := s.lockFunding(ctx, a.TenantID, srcID)
	if lerr != nil {
		_ = s.Storage.Delete(ctx, path)
		return nil, false, lerr
	}
	if err := s.ensureBatchOpen(ctx, a.TenantID, batchID); err != nil {
		release()
		_ = s.Storage.Delete(ctx, path)
		return nil, false, err
	}
	s.applyProviderDefaults(ctx, d)
	if err := s.finalize(ctx, d, pending, pendingReason); err != nil {
		release()
		_ = s.Storage.Delete(ctx, path)
		return nil, false, err
	}
	if err := s.Repo.CreateDocument(ctx, d); err != nil {
		release()
		_ = s.Storage.Delete(ctx, path)
		// Carrera de doble subida: el índice único ganó; devolver el
		// comprobante existente en vez de error/duplicado.
		if existing, ferr := s.findExistingBySHA(ctx, a.TenantID, sha); ferr == nil && existing != nil {
			return existing, true, nil
		}
		if existing, ferr := s.findExistingByUUID(ctx, a.TenantID, d.UUID, ""); ferr == nil && existing != nil {
			return existing, true, nil
		}
		if strings.Contains(err.Error(), "ya existe") {
			return nil, false, shared.Conflict(fmt.Sprintf("el archivo %s ya se había subido antes (mismo contenido)", f.Name))
		}
		return nil, false, err
	}
	release()
	if s.SATEnabled && d.UUID != "" {
		_, _ = s.VerifySAT(ctx, a, d.ID)
	}
	s.linkPaymentComplement(ctx, a, d)
	saved, err := s.Repo.GetDocument(ctx, a.TenantID, d.ID)
	if err != nil {
		return d, false, nil
	}
	s.audit(ctx, a, "comprobante_subido", fmt.Sprintf("%s subió %s (%s) y quedó con estado %s. El original se guardó sin cambios.%s", a.Name, saved.FileName, labelDoc(saved), saved.Status, findingNote(saved)))
	return saved, false, nil
}

func applyExtracted(d *rec.Document, e *ports.Extracted) {
	// Frontera de confianza: IA, XML, PDF y cualquier extractor futuro
	// entregan dato no confiable. Nada entra crudo ni sin tope a la base,
	// la pantalla, el CSV/XLSX o la auditoría (segundo orden: XSS/log/
	// fórmula aunque el front escape). El original en custodia no se toca.
	d.Kind = e.Kind
	if !rec.ValidKind(d.Kind) {
		d.Kind = "ticket"
	}
	d.IssuerRFC, d.IssuerName, d.ReceiverRFC = rec.NormalizeRFC(e.IssuerRFC), shared.CleanText(e.IssuerName, 200), rec.NormalizeRFC(e.ReceiverRFC)
	if d.IssuerRFC != "" && !rec.ValidRFC(d.IssuerRFC) {
		d.IssuerRFC = ""
	}
	if d.ReceiverRFC != "" && !rec.ValidRFC(d.ReceiverRFC) {
		d.ReceiverRFC = ""
	}
	d.Folio, d.UUID = shared.CleanText(e.Folio, 64), strings.ToUpper(strings.TrimSpace(e.UUID))
	if d.UUID != "" && !validCFDIUUID(d.UUID) {
		d.UUID = ""
	}
	if v := shared.CleanText(e.IssuedAt, 10); v != "" {
		if _, err := time.Parse("2006-01-02", v); err == nil {
			d.IssuedAt = &v
		}
	}
	d.SubtotalCents, d.TaxCents, d.DiscountCents, d.TotalCents = e.SubtotalCents, e.TaxCents, e.DiscountCents, e.TotalCents
	if cur := strings.ToUpper(shared.CleanText(e.Currency, 3)); len(cur) == 3 {
		ok := true
		for _, r := range cur {
			if r < 'A' || r > 'Z' {
				ok = false
			}
		}
		if ok {
			d.Currency = cur
		}
	}
	d.Description = shared.CleanText(e.Description, 1000)
	// Evidencia persistente de la lectura: tipo/relacionados,
	// procedencia y foto cruda. En relectura se anexa, no se pisa la
	// foto anterior.
	d.CFDIType = strings.ToUpper(shared.CleanText(e.CFDIType, 1))
	switch d.CFDIType {
	case "", "I", "E", "P", "N", "T":
	default:
		d.CFDIType = ""
	}
	d.CFDIRelationType = shared.CleanText(e.RelationType, 2)
	d.RelatedUUIDs = nil
	for _, u := range e.RelatedUUIDs {
		if len(d.RelatedUUIDs) >= 50 {
			break
		}
		if u = strings.ToUpper(strings.TrimSpace(u)); validCFDIUUID(u) {
			d.RelatedUUIDs = append(d.RelatedUUIDs, u)
		}
	}
	if prov := shared.CleanText(e.Provenance, 120); prov != "" {
		if d.ExtractionProvenance != "" && d.ExtractionProvenance != prov {
			d.ExtractionProvenance = shared.CleanText(d.ExtractionProvenance+" + relectura:"+prov, 500)
		} else {
			d.ExtractionProvenance = prov
		}
	}
	if raw := shared.CleanText(e.RawSnapshot, 1000); raw != "" {
		if d.ExtractionRawSnapshot != "" && d.ExtractionRawSnapshot != raw {
			d.ExtractionRawSnapshot = shared.CleanText(d.ExtractionRawSnapshot+" | relectura: "+raw, 2000)
		} else {
			d.ExtractionRawSnapshot = raw
		}
	}
	// Marcador visible en descripción (compatibilidad): el campo
	// persistido manda en finalize/ApproveDocument.
	if d.CFDIType != "" && d.CFDIType != "I" {
		marker := "[CFDI tipo " + d.CFDIType
		if d.CFDIRelationType != "" {
			marker += " relación " + d.CFDIRelationType
		}
		if len(d.RelatedUUIDs) > 0 {
			marker += " relacionado " + strings.Join(d.RelatedUUIDs, ",")
		}
		marker += "]"
		if !strings.Contains(d.Description, marker) {
			d.Description = shared.CleanText(d.Description+" "+marker, 1000)
		}
	} else if len(d.RelatedUUIDs) > 0 {
		note := "[CFDI relacionado " + strings.Join(d.RelatedUUIDs, ",") + "]"
		if !strings.Contains(d.Description, note) {
			d.Description = shared.CleanText(d.Description+" "+note, 1000)
		}
	}
	d.PaymentForm, d.PaymentMethod, d.CFDIUse = shared.CleanText(e.PaymentForm, 2), strings.ToUpper(shared.CleanText(e.PaymentMethod, 3)), strings.ToUpper(shared.CleanText(e.CFDIUse, 3))
	if e.SealStatus != "" {
		d.CFDISealStatus, d.CFDISealMessage = rec.NormalizeSealStatus(e.SealStatus), shared.CleanText(e.SealMessage, 500)
	}
	d.RetentionISRCents, d.RetentionIVACents = e.RetentionISRCents, e.RetentionIVACents
	// Desglose leído IVA/IEPS persistido tal cual; la base IVA entra
	// como no acreditable y finalize/ApplyServerTaxRules decide
	// acreditable/por acreditar/no. IEPS nunca acredita.
	d.IVACents, d.IEPSCents = e.IVACents, e.IEPSCents
	d.CreditableIVACents, d.NonCreditableIVACents, d.PendingCreditableIVACents = 0, e.IVACents, 0
	if d.Kind == "cfdi" || d.UUID != "" {
		if d.CFDIStatus == "" || d.CFDIStatus == "desconocido" || d.CFDIStatus == "no_aplica" {
			d.CFDIStatus = "sin_verificar"
		}
		f := false
		d.Deductible = &f
		d.DeductibleReason = "CFDI sin verificar ante el SAT: no deducible hasta confirmarlo vigente."
		if d.SATMessage == "" {
			d.SATMessage = "Sin verificar ante el SAT. Estructura/sello presentes o PDF no equivalen a verificación de vigencia."
		}
	}
}

// ParseCFDI reads a CFDI 4.0 XML (namespaces ignored by local name).
//
// Estricto a propósito: un XML fabricado con UUID/montos plausibles no
// debe salir deducible. Se exige versión 4.0, TipoDeComprobante,
// Emisor/Receptor con RFC válido, Fecha real, montos decimales sin
// signo que cuadren dentro de 1 centavo, conceptos que sumen el
// SubTotal, desglose IVA/IEPS y timbre con UUID válido y sellos con
// formato plausible. Lo que falte no se inventa ni se ajusta: el
// documento entra a custodia en revisión (Pending) y no deducible.
// Ojo: sello presente NO es verificación criptográfica de la cadena
// original ni consulta SAT; la deducibilidad exige CFDIStatus=vigente
// (ver applyAccounting/VerifySAT).
func ParseCFDI(data []byte) (*ports.Extracted, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("el archivo XML está vacío")
	}
	upper := bytes.ToUpper(data)
	if bytes.Contains(upper, []byte("<!DOCTYPE")) || bytes.Contains(upper, []byte("<!ENTITY")) {
		return nil, fmt.Errorf("XML rechazado por seguridad (XXE/entidades)")
	}
	out := &ports.Extracted{Kind: "cfdi", Currency: "MXN", Provenance: "xml_cfdi"}
	var issues []string
	issue := func(format string, args ...any) {
		if len(issues) < 50 {
			issues = append(issues, shared.CleanText(fmt.Sprintf(format, args...), 300))
		}
	}
	amountRe := regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]{1,6})?$`)
	// strictAmount: monto CFDI sin signo, sin comas ni símbolos. ok=false
	// si viene mal formado (nunca se convierte en 0 en silencio).
	strictAmount := func(name, s string) (int64, bool) {
		s = strings.TrimSpace(s)
		if s == "" {
			return 0, false
		}
		if !amountRe.MatchString(s) || len(s) > 18 {
			issue("el monto %s (%q) no tiene formato válido de CFDI", name, s)
			return 0, false
		}
		c, err := shared.ParseDecimal(s)
		if err != nil {
			issue("el monto %s (%q) no se pudo leer", name, s)
			return 0, false
		}
		return int64(c), true
	}
	sealRe := regexp.MustCompile(`^[A-Za-z0-9+/=]{50,}$`)
	certNoRe := regexp.MustCompile(`^[0-9]{20}$`)
	rfcOK := func(s string) bool { return rec.ValidRFC(s) }

	var concepts []string
	var stack []string
	var version, fechaRaw, timbreFecha string
	var subtotalOK, totalOK bool
	var descuentoOK = true
	var trasladadosTotal, retenidosTotal int64
	var hasTrasladadosTotal, hasRetenidosTotal bool
	var sumTraslados, sumRetenciones, sumConceptos int64
	var nComprobante, nEmisor, nReceptor, nConceptos, nConcepto, nImpuestos, nTimbre int
	var hasPagos, hasNomina, hasCartaPorte bool
	var sello, certificado, noCertificado string
	var selloCFD, selloSAT, noCertSAT, rfcProvCertif string
	var tipoCambio string
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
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
					return strings.TrimSpace(a.Value)
				}
			}
			return ""
		}
		parent, grand := "", ""
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		if len(stack) > 1 {
			grand = stack[len(stack)-2]
		}
		switch se.Name.Local {
		case "Comprobante":
			nComprobante++
			if len(stack) != 0 {
				issue("hay un nodo Comprobante anidado")
			}
			version = attr("Version")
			out.CFDIType = strings.ToUpper(attr("TipoDeComprobante"))
			out.Folio = attr("Serie") + attr("Folio")
			fechaRaw = attr("Fecha")
			out.SubtotalCents, subtotalOK = strictAmount("SubTotal", attr("SubTotal"))
			out.TotalCents, totalOK = strictAmount("Total", attr("Total"))
			if v := attr("Descuento"); v != "" {
				out.DiscountCents, descuentoOK = strictAmount("Descuento", v)
			}
			out.PaymentForm = attr("FormaPago")
			out.PaymentMethod = strings.ToUpper(attr("MetodoPago"))
			if m := attr("Moneda"); m != "" {
				out.Currency = strings.ToUpper(m)
			}
			tipoCambio = attr("TipoCambio")
			sello, certificado, noCertificado = attr("Sello"), attr("Certificado"), attr("NoCertificado")
			if le := attr("LugarExpedicion"); !regexp.MustCompile(`^[0-9]{5}$`).MatchString(le) {
				issue("falta LugarExpedicion válido (código postal de 5 dígitos)")
			}
		case "CfdiRelacionados":
			if parent != "Comprobante" {
				issue("CfdiRelacionados fuera de Comprobante")
			}
			out.RelationType = attr("TipoRelacion")
			if !regexp.MustCompile(`^[0-9]{2}$`).MatchString(out.RelationType) {
				issue("TipoRelacion de CFDI relacionados no es código SAT de dos dígitos")
			}
		case "CfdiRelacionado":
			u := strings.ToUpper(attr("UUID"))
			if !validCFDIUUID(u) {
				issue("un CFDI relacionado trae UUID con formato inválido")
			} else {
				out.RelatedUUIDs = append(out.RelatedUUIDs, u)
			}
		case "Emisor":
			if parent == "Comprobante" {
				nEmisor++
				out.IssuerRFC = rec.NormalizeRFC(attr("Rfc"))
				out.IssuerName = attr("Nombre")
				out.IssuerRegimen = attr("RegimenFiscal")
			}
		case "Receptor":
			if parent == "Comprobante" {
				nReceptor++
				out.ReceiverRFC = rec.NormalizeRFC(attr("Rfc"))
				out.CFDIUse = strings.ToUpper(attr("UsoCFDI"))
				if !regexp.MustCompile(`^[0-9]{5}$`).MatchString(attr("DomicilioFiscalReceptor")) {
					issue("falta DomicilioFiscalReceptor válido (5 dígitos)")
				}
				if !regexp.MustCompile(`^[0-9]{3}$`).MatchString(attr("RegimenFiscalReceptor")) {
					issue("falta RegimenFiscalReceptor válido (3 dígitos)")
				}
			}
		case "Conceptos":
			if parent == "Comprobante" {
				nConceptos++
			}
		case "Concepto":
			if parent == "Conceptos" && grand == "Comprobante" {
				nConcepto++
				if nConcepto > 1000 {
					return nil, fmt.Errorf("XML rechazado por seguridad (demasiados conceptos)")
				}
				if desc := shared.CleanText(attr("Descripcion"), 200); desc != "" && len(concepts) < 20 {
					concepts = append(concepts, desc)
				}
				if attr("ClaveProdServ") == "" || attr("ClaveUnidad") == "" || attr("Descripcion") == "" {
					issue("un concepto no trae ClaveProdServ/ClaveUnidad/Descripcion")
				}
				if v, okAmt := strictAmount("Importe de concepto", attr("Importe")); okAmt {
					sumConceptos += v
				} else {
					issue("un concepto no trae Importe válido")
				}
				if _, okAmt := strictAmount("Cantidad de concepto", attr("Cantidad")); !okAmt {
					issue("un concepto no trae Cantidad válida")
				}
				if _, okAmt := strictAmount("ValorUnitario de concepto", attr("ValorUnitario")); !okAmt {
					issue("un concepto no trae ValorUnitario válido")
				}
			}
		case "Impuestos":
			if parent == "Comprobante" {
				nImpuestos++
				if v := attr("TotalImpuestosTrasladados"); v != "" {
					trasladadosTotal, hasTrasladadosTotal = strictAmount("TotalImpuestosTrasladados", v)
				}
				if v := attr("TotalImpuestosRetenidos"); v != "" {
					retenidosTotal, hasRetenidosTotal = strictAmount("TotalImpuestosRetenidos", v)
				}
			}
		case "Traslado":
			if parent == "Traslados" && grand == "Impuestos" && len(stack) == 3 {
				imp := attr("Impuesto")
				if imp != "001" && imp != "002" && imp != "003" {
					issue("un traslado trae Impuesto desconocido (%q)", imp)
				}
				if strings.EqualFold(attr("TipoFactor"), "Exento") {
					break
				}
				v, okAmt := strictAmount("Importe de traslado", attr("Importe"))
				if !okAmt {
					issue("un traslado no trae Importe válido")
					break
				}
				sumTraslados += v
				switch imp {
				case "002":
					out.IVACents += v
				case "003":
					out.IEPSCents += v
				}
			}
		case "Retencion":
			if parent == "Retenciones" && grand == "Impuestos" && len(stack) == 3 {
				v, okAmt := strictAmount("Importe de retención", attr("Importe"))
				if !okAmt {
					issue("una retención no trae Importe válido")
					break
				}
				sumRetenciones += v
				switch attr("Impuesto") {
				case "001":
					out.RetentionISRCents += v
				case "002":
					out.RetentionIVACents += v
				default:
					issue("una retención trae Impuesto desconocido (%q)", attr("Impuesto"))
				}
			}
		case "Pagos":
			hasPagos = true
		case "DoctoRelacionado":
			u := strings.ToUpper(attr("IdDocumento"))
			if validCFDIUUID(u) {
				out.RelatedUUIDs = append(out.RelatedUUIDs, u)
			} else if u != "" {
				issue("un DoctoRelacionado del complemento de pago trae UUID inválido")
			}
		case "Nomina":
			hasNomina = true
		case "CartaPorte":
			hasCartaPorte = true
		case "TimbreFiscalDigital":
			nTimbre++
			if parent != "Complemento" || grand != "Comprobante" {
				issue("el TimbreFiscalDigital no está en el Complemento del Comprobante")
			}
			out.UUID = strings.ToUpper(attr("UUID"))
			timbreFecha = attr("FechaTimbrado")
			rfcProvCertif = rec.NormalizeRFC(attr("RfcProvCertif"))
			selloCFD, selloSAT, noCertSAT = attr("SelloCFD"), attr("SelloSAT"), attr("NoCertificadoSAT")
			if v := attr("Version"); v != "" && v != "1.1" {
				issue("versión de timbre no soportada (%q)", v)
			}
		}
		if len(stack) >= 64 {
			return nil, fmt.Errorf("XML rechazado por seguridad (anidamiento excesivo)")
		}
		stack = append(stack, se.Name.Local)
	}
	if nComprobante == 0 {
		return nil, fmt.Errorf("no es un CFDI (falta el nodo Comprobante)")
	}
	if version != "4.0" {
		return nil, fmt.Errorf("versión de CFDI no soportada: %q. Se requiere 4.0", version)
	}
	if nComprobante > 1 {
		issue("hay más de un nodo Comprobante")
	}
	if nEmisor != 1 || nReceptor != 1 {
		issue("debe haber exactamente un Emisor y un Receptor (hay %d/%d)", nEmisor, nReceptor)
	}
	if !rfcOK(out.IssuerRFC) {
		issue("el RFC del Emisor no tiene formato válido")
	}
	if !rfcOK(out.ReceiverRFC) {
		issue("el RFC del Receptor no tiene formato válido")
	}
	if out.IssuerName == "" {
		issue("falta el Nombre del Emisor")
	}
	if !regexp.MustCompile(`^[0-9]{3}$`).MatchString(out.IssuerRegimen) {
		issue("falta RegimenFiscal del Emisor válido (3 dígitos)")
	}
	if !regexp.MustCompile(`^[A-Z]{1,2}[0-9]{2}$`).MatchString(out.CFDIUse) {
		issue("falta UsoCFDI válido del Receptor")
	}
	// Fecha estricta AAAA-MM-DDTHH:MM:SS y fecha real; nada de truncar.
	fecha, ferr := time.Parse("2006-01-02T15:04:05", fechaRaw)
	if ferr != nil {
		issue("la Fecha del CFDI (%q) no es una fecha/hora válida AAAA-MM-DDTHH:MM:SS", fechaRaw)
	} else {
		out.IssuedAt = fecha.Format("2006-01-02")
		if fecha.Year() < 2022 {
			issue("la Fecha del CFDI es anterior a la vigencia del CFDI 4.0")
		}
	}
	if !subtotalOK {
		issue("falta SubTotal válido")
	}
	if !totalOK {
		issue("falta Total válido")
	}
	if !descuentoOK {
		issue("el Descuento no es válido")
	}
	if out.DiscountCents > out.SubtotalCents && subtotalOK {
		issue("el Descuento supera al SubTotal")
	}
	if !regexp.MustCompile(`^[A-Z]{3}$`).MatchString(out.Currency) {
		issue("la Moneda (%q) no es código de tres letras", out.Currency)
	}
	if out.Currency != "MXN" && out.Currency != "XXX" {
		if tc, okAmt := strictAmount("TipoCambio", tipoCambio); !okAmt || tc <= 0 {
			issue("CFDI en moneda distinta a MXN sin TipoCambio válido")
		}
	}
	// Tipo de comprobante y reglas por tipo.
	switch out.CFDIType {
	case "I", "E":
		if out.PaymentMethod != "PUE" && out.PaymentMethod != "PPD" {
			issue("MetodoPago debe ser PUE o PPD en CFDI de ingreso/egreso")
		}
		if !regexp.MustCompile(`^[0-9]{2}$`).MatchString(out.PaymentForm) {
			issue("FormaPago debe ser código SAT de dos dígitos")
		}
		if out.PaymentMethod == "PPD" && out.PaymentForm != "99" {
			issue("CFDI PPD debe traer FormaPago 99 (por definir)")
		}
		if totalOK && out.TotalCents <= 0 {
			issue("el Total de un CFDI de ingreso/egreso debe ser mayor a cero")
		}
		if nConceptos != 1 || nConcepto == 0 {
			issue("faltan Conceptos del CFDI")
		}
		if out.CFDIType == "E" && len(out.RelatedUUIDs) == 0 {
			issue("CFDI de egreso (nota de crédito) sin CFDI relacionado")
		}
	case "P":
		if !hasPagos {
			issue("CFDI de pago sin complemento Pagos")
		}
		if len(out.RelatedUUIDs) == 0 {
			issue("complemento de pago sin DoctoRelacionado (UUID del CFDI pagado)")
		}
		if out.TotalCents != 0 || out.SubtotalCents != 0 {
			issue("el CFDI de pago debe traer SubTotal y Total en cero")
		}
	case "N":
		if !hasNomina {
			issue("CFDI de nómina sin complemento Nomina")
		}
	case "T":
		if !hasCartaPorte {
			issue("CFDI de traslado sin complemento CartaPorte")
		}
	default:
		issue("TipoDeComprobante ausente o no válido (%q); debe ser I, E, P, N o T", out.CFDIType)
	}
	if nConcepto > 0 && subtotalOK {
		if diff := sumConceptos - out.SubtotalCents; diff > 1 || diff < -1 {
			issue("los Importe de conceptos no suman el SubTotal (diferencia de $%.2f)", float64(diff)/100)
		}
	}
	// Impuestos: desglose manda; el total declarado debe coincidir.
	if hasTrasladadosTotal && nImpuestos > 0 {
		if diff := trasladadosTotal - sumTraslados; (diff > 1 || diff < -1) && sumTraslados > 0 {
			issue("TotalImpuestosTrasladados no coincide con el desglose IVA/IEPS (diferencia de $%.2f)", float64(diff)/100)
		}
		if sumTraslados == 0 && trasladadosTotal > 0 {
			issue("hay impuestos trasladados sin desglose IVA/IEPS; no se acredita IVA sin desglose")
		}
	}
	if hasRetenidosTotal && sumRetenciones > 0 {
		if diff := retenidosTotal - sumRetenciones; diff > 1 || diff < -1 {
			issue("TotalImpuestosRetenidos no coincide con el desglose de retenciones (diferencia de $%.2f)", float64(diff)/100)
		}
	}
	out.TaxCents = sumTraslados
	if out.TaxCents == 0 && hasTrasladadosTotal {
		out.TaxCents = trasladadosTotal
	}
	if subtotalOK && totalOK {
		diff := out.SubtotalCents - out.DiscountCents + out.TaxCents -
			out.RetentionISRCents - out.RetentionIVACents - out.TotalCents
		if diff > 1 || diff < -1 {
			issue("SubTotal-descuento+impuestos-retenciones no cuadra con el Total (diferencia de $%.2f); no se ajustó ningún monto", float64(diff)/100)
		}
	}
	// Timbre y sellos: presencia/formato, no verificación criptográfica.
	if nTimbre != 1 {
		issue("debe haber exactamente un TimbreFiscalDigital (hay %d); sin timbre no es CFDI válido", nTimbre)
	}
	if !validCFDIUUID(out.UUID) {
		issue("el UUID del timbre no tiene formato válido de folio fiscal")
	}
	if tf, terr := time.Parse("2006-01-02T15:04:05", timbreFecha); terr != nil {
		issue("FechaTimbrado ausente o no válida")
	} else if ferr == nil && tf.Before(fecha) {
		issue("FechaTimbrado es anterior a la Fecha del comprobante")
	}
	if !rfcOK(rfcProvCertif) {
		issue("RfcProvCertif del timbre no tiene formato válido")
	}
	out.SealPresent = sealRe.MatchString(sello) && sealRe.MatchString(certificado) &&
		certNoRe.MatchString(noCertificado) && sealRe.MatchString(selloCFD) &&
		sealRe.MatchString(selloSAT) && certNoRe.MatchString(noCertSAT)
	if !out.SealPresent {
		issue("faltan Sello/Certificado/NoCertificado o sellos del timbre con formato válido; no se puede confiar en la estructura")
	}
	// Verificación criptográfica real del sello del emisor: cadena
	// original CFDI 4.0 + certificado X.509 incluido + firma RSA-SHA256.
	// Inválido = revisión y no deducible; verificado no sustituye la
	// vigencia SAT ni verifica el SelloSAT (sin certificado SAT no se
	// inventa esa prueba).
	seal := verifyCFDSeal(data)
	out.SealStatus, out.SealMessage = seal.Status, seal.Message
	if seal.Status == rec.SealInvalido {
		issue("%s", seal.Message)
	}
	out.Description = strings.Join(concepts, "; ")
	out.StructureIssues = issues
	out.RawSnapshot = fmt.Sprintf("tipo=%s uuid=%s fecha=%s subtotal=%d iva=%d ieps=%d descuento=%d ret_isr=%d ret_iva=%d total=%d relacionados=%s (centavos, tal como vienen en el XML)",
		out.CFDIType, out.UUID, fechaRaw, out.SubtotalCents, out.IVACents, out.IEPSCents,
		out.DiscountCents, out.RetentionISRCents, out.RetentionIVACents, out.TotalCents,
		strings.Join(out.RelatedUUIDs, ","))
	switch {
	case len(issues) > 0:
		out.Pending = true
		out.Reason = "CFDI en revisión: " + strings.Join(issues, "; ") +
			". No es deducible hasta corregirlo/verificarlo vigente ante el SAT."
	case out.CFDIType != "I":
		nombres := map[string]string{"E": "egreso (nota de crédito)", "P": "pago (complemento REP)", "N": "nómina", "T": "traslado"}
		out.Pending = true
		out.Reason = fmt.Sprintf("CFDI de %s relacionado con %s: no suma como gasto de compra ni es deducible como tal; requiere revisión para ligarlo/registrarlo donde corresponde.",
			nombres[out.CFDIType], strings.Join(out.RelatedUUIDs, ", "))
	default:
		if out.SealStatus == rec.SealVerificado {
			out.Reason = "CFDI de ingreso con sello del emisor verificado contra su cadena original y certificado; falta verificar vigencia ante el SAT y revisión 69-B para deducirlo."
		} else {
			out.Reason = "CFDI de ingreso con estructura y sellos presentes; falta verificar vigencia ante el SAT para deducirlo."
		}
	}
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
	Imported   int                `json:"imported"`
	Duplicates int                `json:"duplicates"`
	Errors     []string           `json:"errors"`
	Statement  *rec.BankStatement `json:"statement,omitempty"`
}

// bankStatementRepo es opcional en la interfaz general para no romper
// fakes de prueba; el repo Postgres lo implementa completo.
type bankStatementRepo interface {
	CreateBankStatement(ctx context.Context, st *rec.BankStatement) error
	UpdateBankStatementImport(ctx context.Context, st *rec.BankStatement) error
	FindBankStatementBySHA(ctx context.Context, tenantID, batchID, sha string) (*rec.BankStatement, error)
	GetBankStatement(ctx context.Context, tenantID, id string) (*rec.BankStatement, error)
	ListBankStatements(ctx context.Context, tenantID, batchID string) ([]rec.BankStatement, error)
	LinkTransactionStatement(ctx context.Context, tenantID, batchID, rowHash, statementID string, statementSeq int) error
}

// statementRefreshRepo permite, al reimportar el MISMO documento (mismo
// SHA), reconocer cada renglón por su posición y refrescar concepto y
// referencia si el lector mejoró, sin duplicar movimientos ya importados
// con la descripción anterior. Opcional para no romper fakes.
type statementRefreshRepo interface {
	ListBankStatementTransactions(ctx context.Context, tenantID, statementID string) ([]rec.BankTransaction, error)
	RefreshTransactionFromStatement(ctx context.Context, tenantID, statementID, txnID, description, reference, rowHash, status string) error
}

// SummarizeBankStatement calcula los totales leídos del documento:
// abonos, cargos, neto, saldo inicial derivado y diferencia de la cadena
// de saldos (saldo inicial + neto - saldo final; 0 = cuadra).
func SummarizeBankStatement(st *rec.BankStatement, txns []rec.BankTransaction) {
	st.ParsedCount = len(txns)
	st.CreditsCents, st.DebitsCents, st.NetCents = 0, 0, 0
	st.OpeningBalanceCents, st.ClosingBalanceCents, st.BalanceDifferenceCents = nil, nil, nil
	st.FirstTxnDate, st.LastTxnDate = "", ""
	for i := range txns {
		t := &txns[i]
		if t.AmountCents >= 0 {
			st.CreditsCents += t.AmountCents
		} else {
			st.DebitsCents += -t.AmountCents
		}
		st.NetCents += t.AmountCents
		if st.FirstTxnDate == "" || t.TxnDate < st.FirstTxnDate {
			st.FirstTxnDate = t.TxnDate
		}
		if t.TxnDate > st.LastTxnDate {
			st.LastTxnDate = t.TxnDate
		}
	}
	// Cadena de saldos en el orden leído del documento.
	var firstBal, lastBal *int64
	var firstAmt int64
	for i := range txns {
		if txns[i].BalanceCents != nil {
			if firstBal == nil {
				b := *txns[i].BalanceCents
				firstBal, firstAmt = &b, txns[i].AmountCents
			}
			b := *txns[i].BalanceCents
			lastBal = &b
		}
	}
	if firstBal != nil && lastBal != nil {
		opening := *firstBal - firstAmt
		st.OpeningBalanceCents = &opening
		st.ClosingBalanceCents = lastBal
		diff := opening + st.NetCents - *lastBal
		st.BalanceDifferenceCents = &diff
	}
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
	if len(data) > 15<<20 {
		return nil, nil, shared.Validation("el estado de cuenta supera el límite de 15 MB; divídelo por periodo")
	}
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
			TxnDate: date, Description: shared.CleanText(get(row, cDesc), 500), Reference: shared.CleanText(get(row, cRef), 200),
			AmountCents: amount, BalanceCents: balance, Status: "sin_conciliar",
		})
	}
	return out, errs, nil
}

func (s IngestionService) ImportCSV(ctx context.Context, a Actor, batchID string, data []byte, fileName ...string) (*ImportResult, error) {
	batch, err := s.Repo.GetBatch(ctx, a.TenantID, batchID)
	if err != nil {
		return nil, err
	}
	if batch.Status == "cerrado" {
		return nil, shared.Conflict("ese lote está cerrado; reábrelo con un motivo o usa un lote complementario")
	}
	name := "estado-de-cuenta"
	if len(fileName) > 0 && strings.TrimSpace(fileName[0]) != "" {
		name = filepath.Base(strings.TrimSpace(fileName[0]))
	}
	isPDF := bytes.HasPrefix(data, []byte("%PDF"))
	mime := "text/csv"
	if isPDF {
		mime = "application/pdf"
		if !strings.HasSuffix(strings.ToLower(name), ".pdf") {
			name += ".pdf"
		}
	} else if !strings.HasSuffix(strings.ToLower(name), ".csv") {
		name += ".csv"
	}
	// Custodia primero: el documento original queda intacto byte por byte
	// con su SHA-256, se lea o no se lea, para compararlo contra lo
	// importado. Reimportar el mismo archivo en el lote reusa su registro.
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	stmtRepo, hasStmtRepo := s.Repo.(bankStatementRepo)
	var stmt *rec.BankStatement
	stmtExisted := false
	if hasStmtRepo && s.Storage != nil {
		if existing, ferr := stmtRepo.FindBankStatementBySHA(ctx, a.TenantID, batchID, sha); ferr == nil && existing != nil {
			stmt = existing
			stmtExisted = true
		} else {
			stmt = &rec.BankStatement{
				ID: security.NewID(), TenantID: a.TenantID, BatchID: batchID,
				FileName: name, Mime: mime, SizeBytes: int64(len(data)), SHA256: sha,
				Status: "error", CreatedBy: a.ID, CreatedByName: a.Name,
			}
			path, serr := s.Storage.Save(ctx, a.TenantID, batchID, stmt.ID, name, data)
			if serr != nil {
				return nil, serr
			}
			stmt.StoragePath = path
			if cerr := stmtRepo.CreateBankStatement(ctx, stmt); cerr != nil {
				_ = s.Storage.Delete(ctx, path)
				return nil, cerr
			}
		}
	}
	var txns []rec.BankTransaction
	var errs []string
	if isPDF {
		txns, errs, err = ParseBankPDF(ctx, data)
	} else {
		txns, errs, err = ParseBankCSV(data)
	}
	if err != nil {
		if stmt != nil {
			stmt.Status = "error"
			stmt.ErrorsCount = 1
			_ = stmtRepo.UpdateBankStatementImport(ctx, stmt)
			s.audit(ctx, a, "estado_cuenta_guardado", fmt.Sprintf("%s subió el estado de cuenta %s al lote %s; el original quedó en custodia pero no se reconocieron movimientos.", a.Name, name, batch.Folio))
		}
		return nil, err
	}
	// Al reimportar el mismo documento, los renglones ya ligados se
	// reconocen por posición: si el lector cambió cómo separa concepto
	// y detalle, el hash cambia pero el movimiento es el mismo y no debe
	// duplicarse; se refresca su descripción para que coincida con el PDF.
	var linkedBySeq map[int]rec.BankTransaction
	var refreshRepo statementRefreshRepo
	if stmtExisted && stmt != nil {
		if rr, ok := s.Repo.(statementRefreshRepo); ok {
			refreshRepo = rr
			if linked, lerr := rr.ListBankStatementTransactions(ctx, a.TenantID, stmt.ID); lerr == nil {
				linkedBySeq = map[int]rec.BankTransaction{}
				for _, lt := range linked {
					if lt.StatementSeq > 0 {
						linkedBySeq[lt.StatementSeq] = lt
					}
				}
			}
		}
	}
	res := &ImportResult{Errors: errs, Statement: stmt}
	if res.Errors == nil {
		res.Errors = []string{}
	}
	for i := range txns {
		t := &txns[i]
		t.ID = security.NewID()
		t.TenantID = a.TenantID
		t.BatchID = batchID
		// Posición exacta en el documento (1..n, en el orden leído): el
		// listado sigue el estado de cuenta, no solo la fecha.
		t.StatementSeq = i + 1
		if stmt != nil {
			t.StatementID = stmt.ID
		}
		t.RowHash = RowHash(batchID, t.TxnDate, t.Description, t.Reference, t.AmountCents, t.BalanceCents)
		if prev, ok := linkedBySeq[t.StatementSeq]; ok && prev.TxnDate == t.TxnDate &&
			prev.AmountCents == t.AmountCents && sameCents(prev.BalanceCents, t.BalanceCents) {
			if refreshRepo != nil {
				_ = refreshRepo.RefreshTransactionFromStatement(ctx, a.TenantID, stmt.ID, prev.ID, t.Description, t.Reference, t.RowHash, t.Status)
			}
			res.Duplicates++
			continue
		}
		if exists, _ := s.Repo.TransactionRowExists(ctx, a.TenantID, batchID, t.RowHash); exists {
			// Ya importado antes: se liga a este documento y a su posición
			// para que el orden coincida, sin duplicarlo.
			if stmt != nil && hasStmtRepo {
				_ = stmtRepo.LinkTransactionStatement(ctx, a.TenantID, batchID, t.RowHash, stmt.ID, t.StatementSeq)
			}
			res.Duplicates++
			continue
		}
		if err := s.Repo.CreateTransaction(ctx, t); err != nil {
			if strings.Contains(err.Error(), "ya existe") {
				if stmt != nil && hasStmtRepo {
					_ = stmtRepo.LinkTransactionStatement(ctx, a.TenantID, batchID, t.RowHash, stmt.ID, t.StatementSeq)
				}
				res.Duplicates++
			} else {
				res.Errors = append(res.Errors, err.Error())
			}
			continue
		}
		res.Imported++
	}
	if stmt != nil {
		SummarizeBankStatement(stmt, txns)
		stmt.Status = "importado"
		stmt.ImportedCount = res.Imported
		stmt.DuplicatesCount = res.Duplicates
		stmt.ErrorsCount = len(res.Errors)
		if uerr := stmtRepo.UpdateBankStatementImport(ctx, stmt); uerr == nil {
			if fresh, gerr := stmtRepo.GetBankStatement(ctx, a.TenantID, stmt.ID); gerr == nil && fresh != nil {
				res.Statement = fresh
			}
		}
	}
	s.audit(ctx, a, "banco_importado", fmt.Sprintf("%s importó el estado de cuenta %s al lote %s: %d movimiento(s) nuevo(s), %d duplicado(s), %d error(es). El original quedó en custodia con su huella.", a.Name, name, batch.Folio, res.Imported, res.Duplicates, len(res.Errors)))
	return res, nil
}

func sameCents(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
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
// encabezado trae columnas CARGO/RETIROS, ABONO/DEPÓSITOS y SALDO, el
// signo sale de la columna donde cae cada monto (en -layout las columnas
// conservan su posición); sin encabezado se usa la regla anterior: primer
// monto = movimiento, último = saldo, y con tres montos cargo/abono/saldo.
//
// Algunos bancos parten cada movimiento en varios renglones: fecha y
// concepto primero, detalle después y los montos de retiro/depósito y
// saldo en un renglón posterior (incluso tras un salto de página). Por
// eso, con encabezado de columnas, un renglón con fecha sin montos de
// columna abre un movimiento pendiente que se cierra cuando aparece el
// renglón de montos; los montos dentro del concepto (p. ej. una cuota
// informativa) no cuentan como cargo ni depósito. Un bloque que solo
// trae saldo, sin cargo ni depósito, no es movimiento monetario: se
// conserva visible en $0 e ignorado para conciliar, para que al comparar
// documento vs importado ningún renglón fechado desaparezca en silencio
// ni se invente un cargo que el banco no aplicó. Las fechas sin año
// toman el año del periodo/fecha de corte del estado, no el año en que
// se importa.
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
	// Montos reales: no pedazos de códigos de pie de página o referencias
	// pegadas a letras/puntos (p. ej. "...A12BC34.56" no es un monto).
	amountLocs := func(line string) [][]int {
		var out [][]int
		for _, loc := range amtRe.FindAllStringIndex(line, -1) {
			// El regex puede incluir el espacio previo al monto (\s? tras
			// el $ opcional): el borde real es el primer carácter no
			// espacio. Sin esto, "NOMINA 5000.00" se rechazaba porque el
			// carácter antes del espacio es una letra, y el saldo tras
			// otro monto porque es un dígito.
			start := loc[0]
			for start < loc[1] && line[start] == ' ' {
				start++
			}
			if start > 0 {
				r := rune(line[start-1])
				if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' {
					continue
				}
			}
			if loc[1] < len(line) {
				r := rune(line[loc[1]])
				if unicode.IsLetter(r) || unicode.IsDigit(r) {
					continue
				}
			}
			out = append(out, loc)
		}
		return out
	}
	ctx := statementDateContext(text)
	// Posiciones (centro) de las columnas del encabezado, si aparece.
	cargoCol, abonoCol, saldoCol := -1, -1, -1
	var txns []rec.BankTransaction
	var errs []string
	addErr := func(format string, args ...any) {
		if len(errs) < 20 {
			errs = append(errs, fmt.Sprintf(format, args...))
		}
	}
	type pendiente struct {
		date string
		desc []string
		line int
	}
	var pend *pendiente
	skipUntilHeader := false
	// classify reparte los montos de un renglón entre cargo, abono y saldo
	// según la columna del encabezado; ok=false si ningún monto cae en
	// zona de columnas (montos dentro del concepto no cuentan).
	classify := func(line string, locs [][]int) (amount int64, balance *int64, ok bool) {
		if cargoCol < 0 || abonoCol < 0 {
			return 0, nil, false
		}
		for _, loc := range locs {
			centro := (loc[0] + loc[1]) / 2
			if centro < cargoCol-25 {
				continue
			}
			v := parseAmt(line[loc[0]:loc[1]])
			col, dist := "cargo", abs64(centro-cargoCol)
			if d := abs64(centro - abonoCol); d < dist {
				col, dist = "abono", d
			}
			if saldoCol >= 0 {
				if d := abs64(centro - saldoCol); d < dist {
					col = "saldo"
				}
			}
			ok = true
			switch col {
			case "cargo":
				amount -= abs(v)
			case "abono":
				amount += abs(v)
			case "saldo":
				b := v
				balance = &b
			}
		}
		return amount, balance, ok
	}
	finish := func(p *pendiente, amount int64, balance *int64) {
		// La descripción es el CONCEPTO tal como va en el documento (primer
		// renglón); el detalle posterior (referencias, cuentas, claves)
		// va en Reference. Concatenar todo hacía que lo importado no se
		// pareciera al renglón del PDF al comparar lado a lado.
		var parts []string
		for _, d := range p.desc {
			if d = strings.Join(strings.Fields(d), " "); d != "" {
				parts = append(parts, d)
			}
		}
		desc := "Movimiento del estado de cuenta"
		reference := ""
		if len(parts) > 0 {
			desc = parts[0]
			reference = strings.Join(parts[1:], " · ")
		}
		status := "sin_conciliar"
		if amount == 0 {
			// Bloque fechado sin cargo ni depósito (p. ej. comisión
			// informativa con el saldo igual): visible en $0 para
			// comparar contra el documento, ignorado para conciliar
			// y sin sumar a cargos, abonos ni neto. El motivo lo muestra
			// la pantalla por el estado, sin alterar el concepto leído.
			status = "ignorado"
		}
		if r := []rune(desc); len(r) > 500 {
			desc = string(r[:500])
		}
		if r := []rune(reference); len(r) > 500 {
			reference = string(r[:500])
		}
		txns = append(txns, rec.BankTransaction{TxnDate: p.date, Description: desc, Reference: reference, AmountCents: amount, BalanceCents: balance, Status: status})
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
			skipUntilHeader = false
			continue
		}
		if strings.Contains(line, "\f") {
			// Salto de página: el movimiento pendiente puede continuar en
			// la siguiente página, pero el pie/encabezado de página no es
			// concepto ni monto. Se reanuda al repetir el encabezado.
			if pend != nil {
				skipUntilHeader = true
			}
			line = strings.ReplaceAll(line, "\f", " ")
			up = strings.ToUpper(line)
			if strings.TrimSpace(line) == "" {
				continue
			}
		}
		if skipUntilHeader {
			continue
		}
		if strings.Contains(up, "PERÍODO DEL") || strings.Contains(up, "PERIODO DEL") ||
			strings.Contains(up, "FECHA DE CORTE") {
			continue
		}
		if regexp.MustCompile(`\d{6}\.[A-Z]\d{2}`).MatchString(line) {
			continue // código de pie de página, no es concepto ni monto
		}
		if strings.Contains(up, "SALDO ANTERIOR") || strings.Contains(up, "SALDO FINAL") ||
			strings.Contains(up, "SALDO INICIAL") || strings.Contains(up, "SALDO AL CORTE") {
			continue
		}
		dloc := dateRe.FindStringIndex(line)
		if dloc != nil && cargoCol < 0 && dloc[0] > 3 {
			// Antes del encabezado de columnas, una fecha que no va al
			// inicio es del resumen/periodo ("Resumen del 26 de octubre
			// al 25 de noviembre..."), no un movimiento: no es error.
			continue
		}
		// Una fecha dentro del detalle no abre movimiento nuevo si ya hay
		// uno pendiente; la fecha del movimiento va al inicio del renglón.
		if dloc != nil && pend != nil && dloc[0] > 3 {
			dloc = nil
		}
		locs := amountLocs(line)
		if dloc == nil {
			if pend == nil {
				continue
			}
			if amount, balance, ok := classify(line, locs); ok {
				// Concepto que venga a la izquierda de los montos.
				left := line
				for _, loc := range locs {
					if (loc[0]+loc[1])/2 >= cargoCol-25 {
						left = line[:loc[0]]
						break
					}
				}
				if s := strings.TrimSpace(left); s != "" {
					pend.desc = append(pend.desc, s)
				}
				finish(pend, amount, balance)
				pend = nil
				continue
			}
			if s := strings.TrimSpace(line); s != "" {
				pend.desc = append(pend.desc, s)
			}
			continue
		}
		dm := line[dloc[0]:dloc[1]]
		date, err := ParseBankDate(normalizePDFDate(dm, ctx))
		if err != nil {
			addErr("línea %d: fecha no reconocida (%s)", i+1, strings.TrimSpace(dm))
			continue
		}
		if pend != nil {
			addErr("línea %d: trae fecha pero ningún monto reconocible", pend.line)
			pend = nil
		}
		desc := strings.TrimSpace(amtRe.ReplaceAllString(dateRe.ReplaceAllString(line, ""), ""))
		desc = strings.Join(strings.Fields(desc), " ")
		if amount, balance, ok := classify(line, locs); ok {
			finish(&pendiente{date: date, desc: []string{desc}, line: i + 1}, amount, balance)
			continue
		}
		if cargoCol >= 0 && abonoCol >= 0 {
			// Movimiento partido en varios renglones: los montos vienen
			// después. El concepto conserva también montos informativos.
			rawDesc := strings.TrimSpace(line[dloc[1]:])
			pend = &pendiente{date: date, desc: []string{rawDesc}, line: i + 1}
			continue
		}
		if len(locs) == 0 {
			addErr("línea %d: trae fecha pero ningún monto reconocible", i+1)
			continue
		}
		amts := make([]int64, len(locs))
		for k, loc := range locs {
			amts[k] = parseAmt(line[loc[0]:loc[1]])
		}
		amount := amts[0]
		var balance *int64
		if len(amts) > 1 {
			b := amts[len(amts)-1]
			balance = &b
			if len(amts) > 2 {
				// cargo y abono en columnas: abono - cargo
				amount = abs(amts[1]) - abs(amts[0])
			}
		}
		finish(&pendiente{date: date, desc: []string{desc}, line: i + 1}, amount, balance)
	}
	if pend != nil {
		addErr("línea %d: trae fecha pero ningún monto reconocible", pend.line)
	}
	if len(txns) == 0 {
		return nil, errs, shared.Validation("no se reconocieron movimientos en el PDF: revisa que sea el estado de cuenta con texto (no foto ni escaneo) y renglones con fecha y monto; si tu banco da CSV, prueba con el CSV")
	}
	return txns, errs, nil
}

// statementCtx ubica el periodo del estado para fechar movimientos que
// solo traen día y mes (p. ej. "17 OCT").
type statementCtx struct {
	startMonth int // mes inicial del periodo, 0 si no se conoce
	endMonth   int // mes de corte, 0 si no se conoce
	endYear    int // año de corte, 0 si no se conoce
}

func statementDateContext(text string) statementCtx {
	meses := map[string]int{"ENERO": 1, "FEBRERO": 2, "MARZO": 3, "ABRIL": 4, "MAYO": 5, "JUNIO": 6, "JULIO": 7, "AGOSTO": 8, "SEPTIEMBRE": 9, "SETIEMBRE": 9, "OCTUBRE": 10, "NOVIEMBRE": 11, "DICIEMBRE": 12}
	up := strings.ToUpper(text)
	periodo := regexp.MustCompile(`PER[IÍ]ODO DEL\s+\d{1,2}\s+DE\s+([A-ZÁÉÍÓÚ]+)\s+AL\s+\d{1,2}\s+DE\s+([A-ZÁÉÍÓÚ]+)\s+DEL?\s+(\d{4})`)
	if m := periodo.FindStringSubmatch(up); m != nil {
		year := 0
		fmt.Sscanf(m[3], "%d", &year)
		return statementCtx{startMonth: meses[m[1]], endMonth: meses[m[2]], endYear: year}
	}
	corte := regexp.MustCompile(`FECHA DE CORTE\s+\d{1,2}\s+DE\s+([A-ZÁÉÍÓÚ]+)\s+DE\s+(\d{4})`)
	if m := corte.FindStringSubmatch(up); m != nil {
		year := 0
		fmt.Sscanf(m[2], "%d", &year)
		return statementCtx{endMonth: meses[m[1]], endYear: year}
	}
	return statementCtx{}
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

func normalizePDFDate(s string, ctx statementCtx) string {
	months := map[string]string{"ENE": "01", "FEB": "02", "MAR": "03", "ABR": "04", "MAY": "05", "JUN": "06", "JUL": "07", "AGO": "08", "SEP": "09", "OCT": "10", "NOV": "11", "DIC": "12"}
	up := strings.ToUpper(s)
	for name, num := range months {
		if strings.Contains(up, name) {
			parts := regexp.MustCompile(`\d+`).FindAllString(up, -1)
			if len(parts) >= 1 {
				month := 0
				fmt.Sscanf(num, "%d", &month)
				year := ctx.endYear
				if year == 0 {
					year = time.Now().Year()
				} else if ctx.endMonth > 0 && month > ctx.endMonth {
					// Movimiento de diciembre en un corte de enero: año anterior.
					year--
				}
				yearStr := fmt.Sprintf("%d", year)
				if len(parts) >= 2 {
					yearStr = parts[1]
					if len(yearStr) == 2 {
						yearStr = "20" + yearStr
					}
				}
				day := parts[0]
				if len(day) == 1 {
					day = "0" + day
				}
				return fmt.Sprintf("%s/%s/%s", day, num, yearStr)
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
	if d.Status == "conciliado" {
		return nil, shared.Conflict("ese comprobante ya está conciliado; deshaz la conciliación antes de cambiar su estado SAT")
	}
	if !validCFDIUUID(d.UUID) {
		return nil, shared.Validation("este comprobante no trae UUID válido de CFDI; no se puede consultar al SAT")
	}
	status, msg := "sin_verificar", ""
	checked := false
	if !s.SATEnabled || s.SATVerify == nil {
		msg = "Validación SAT apagada: queda sin verificar y no deducible hasta confirmarlo vigente."
	} else {
		var verr error
		status, msg, verr = s.SATVerify(ctx, d.UUID, d.IssuerRFC, d.ReceiverRFC, d.TotalCents)
		checked = true
		if verr != nil {
			status, msg = "sin_verificar", "El SAT no respondió; queda sin verificar y no deducible hasta confirmarlo."
		}
	}
	// Solo estados cerrados y persistibles; cualquier otra respuesta
	// se degrada a sin_verificar, nunca a vigente.
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "vigente", "cancelado", "no_encontrado", "sin_verificar":
		status = strings.ToLower(strings.TrimSpace(status))
	default:
		status, msg = "sin_verificar", "Respuesta SAT no concluyente; queda sin verificar y no deducible hasta confirmarlo."
	}
	d.CFDIStatus = status
	d.SATMessage = msg
	if checked {
		now := time.Now()
		d.SATCheckedAt = &now
	}
	// Recalcular deducible/IVA/estado con el resultado: vigente puede
	// habilitar deducible; cancelado/no_encontrado sale de totales
	// (requiere_revision) y pierde IVA acreditable. Si era deducible
	// explícito=false por concepto, se respeta solo si sigue vigente.
	if status == "vigente" && d.Deductible != nil && !*d.Deductible &&
		(strings.Contains(d.DeductibleReason, "sin verificar") ||
			strings.Contains(d.DeductibleReason, "cancelado") ||
			strings.Contains(d.DeductibleReason, "no encontrado") ||
			strings.Contains(d.DeductibleReason, "No se confirmó")) {
		d.Deductible, d.DeductibleReason = nil, ""
	}
	pending := d.ExtractionStatus == "pendiente"
	pendingReason := ""
	if pending {
		pendingReason = d.ReviewReason
	}
	// Verificar vigente puede validar y consumir fondos: candado de la
	// fuente (después de la llamada al SAT, no durante) y escritura
	// condicional sobre el estado leído.
	expectedStatus, expectedApproval, expectedTotal := d.Status, d.ApprovalStatus, d.TotalCents
	batch, _ := s.Repo.GetBatch(ctx, a.TenantID, d.BatchID)
	lockIDs := []string{d.FundingSourceID}
	if batch != nil {
		lockIDs = append(lockIDs, batch.FundingSourceID)
	}
	release, err := s.lockFunding(ctx, a.TenantID, lockIDs...)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := s.ensureBatchOpen(ctx, a.TenantID, d.BatchID); err != nil {
		return nil, err
	}
	s.applyProviderDefaults(ctx, d)
	if err := s.finalize(ctx, d, pending, pendingReason); err != nil {
		return nil, err
	}
	if err := s.updateDocumentGuarded(ctx, d, expectedStatus, expectedApproval, expectedTotal); err != nil {
		return nil, err
	}
	s.audit(ctx, a, "cfdi_verificado_sat", fmt.Sprintf("%s consultó el CFDI %s en el SAT: %s. Estado del comprobante: %s.", a.Name, d.UUID, status, d.Status))
	if saved, err := s.Repo.GetDocument(ctx, a.TenantID, id); err == nil && saved != nil {
		return saved, nil
	}
	return d, nil
}

type providerDefaultsFinder interface {
	FindProviderDefaults(ctx context.Context, tenantID, rfc string) (accountCode, category, costCenter string, err error)
}

// applyProviderDefaults prellena cuenta, categoría y centro de costo desde el
// catálogo de proveedores (por RFC) solo en los campos que vienen vacíos.
func (s IngestionService) applyProviderDefaults(ctx context.Context, d *rec.Document) {
	if d == nil || strings.TrimSpace(d.IssuerRFC) == "" {
		return
	}
	if d.AccountingAccount != "" && d.Category != "" && d.CostCenter != "" {
		return
	}
	finder, ok := s.Repo.(providerDefaultsFinder)
	if !ok {
		return
	}
	acc, cat, cc, err := finder.FindProviderDefaults(ctx, d.TenantID, d.IssuerRFC)
	if err != nil {
		return
	}
	if d.AccountingAccount == "" && acc != "" {
		d.AccountingAccount = acc
	}
	if d.Category == "" && cat != "" {
		d.Category = cat
	}
	if d.CostCenter == "" && cc != "" {
		d.CostCenter = cc
	}
}
