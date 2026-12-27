package handlers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"

	"expense-reconciler-go/internal/application/ports"
	apprec "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/infrastructure/ai"
	"expense-reconciler-go/internal/infrastructure/http/dto"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
	"expense-reconciler-go/internal/infrastructure/storage"
)

type DocumentHandler struct {
	Service apprec.IngestionService
	Storage ports.FileStorage
	Audit   func(ctx context.Context, tenantID, actorID, actorName, action, summary string)
}

// docFrom: solo datos capturables. Estado CFDI, deducible, IVA
// acreditable/no acreditable y complemento de pago NO vienen del cliente:
// los deriva el servidor (lectura/SAT/reglas) o se conservan de la captura
// original al editar (ver Update).
func docFrom(req dto.DocumentRequest) *rec.Document {
	return &rec.Document{
		BatchID: req.BatchID, FundingSourceID: req.FundingSourceID, Kind: req.Kind, IssuerRFC: req.IssuerRFC, IssuerName: req.IssuerName,
		ReceiverRFC: req.ReceiverRFC, Folio: req.Folio, UUID: req.UUID, IssuedAt: req.IssuedAt,
		SubtotalCents: req.SubtotalCents, TaxCents: req.TaxCents, IVACents: req.IVACents, IEPSCents: req.IEPSCents, DiscountCents: req.DiscountCents,
		TotalCents: req.TotalCents, Currency: req.Currency, Category: req.Category, Description: req.Description,
		PaymentForm: req.PaymentForm, PaymentMethod: req.PaymentMethod, CFDIUse: req.CFDIUse,
		RetentionISRCents: req.RetentionISRCents, RetentionIVACents: req.RetentionIVACents,
		AccountingAccount: req.AccountingAccount, CostCenter: req.CostCenter,
		ResponsibleName: req.ResponsibleName,
	}
}

func (h DocumentHandler) List(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	// tenant_id/company en query se ignoran: la empresa sale del JWT.
	if !queryIDValido(w, q.Get("batch_id"), "batch_id") {
		return
	}
	if len(q.Get("status")) > 40 || len(q.Get("q")) > 200 {
		WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "los filtros de búsqueda son demasiado largos"})
		return
	}
	tenantID := middleware.TenantID(r.Context())
	p, paginated, ok := parsePage(w, r, map[string]string{"escaneo": "", "emisor": "", "fecha": "", "folio": "", "estado": "", "total": ""}, "escaneo", "asc")
	if !ok {
		return
	}
	if paginated {
		type pager interface {
			ListDocumentsPage(ctx context.Context, tenantID, batchID, status, duplicates, duplicateOf string, open bool, p shared.PageRequest) ([]rec.Document, int64, error)
			DocumentsSummarySQL(ctx context.Context, tenantID, batchID, q string) (map[string]any, error)
		}
		repo, isPager := h.Service.Repo.(pager)
		if !isPager {
			WriteError(w, shared.Validation("paginación no disponible"))
			return
		}
		if q.Get("duplicate_of") != "" && !queryIDValido(w, q.Get("duplicate_of"), "duplicate_of") {
			return
		}
		items, total, err := repo.ListDocumentsPage(r.Context(), tenantID, q.Get("batch_id"), q.Get("status"), q.Get("duplicates"), q.Get("duplicate_of"), q.Get("open") == "1", p)
		if err != nil {
			WriteError(w, err)
			return
		}
		docs := enrichDocuments(r.Context(), h.Service.Repo, tenantID, items)
		resp := map[string]any{"items": docs, "documents": docs, "page": p.Page, "page_size": p.PageSize, "total": total, "total_pages": shared.TotalPages(total, p.PageSize)}
		if q.Get("include_summary") == "1" {
			summary, err := repo.DocumentsSummarySQL(r.Context(), tenantID, q.Get("batch_id"), p.Query)
			if err != nil {
				WriteError(w, err)
				return
			}
			resp["summary"] = summary
		}
		WriteJSON(w, http.StatusOK, resp)
		return
	}
	items, err := h.Service.Repo.ListDocuments(r.Context(), tenantID, q.Get("batch_id"), q.Get("status"), q.Get("q"))
	if err != nil {
		WriteError(w, err)
		return
	}
	docs := enrichDocuments(r.Context(), h.Service.Repo, tenantID, items)
	if q.Get("include_summary") == "1" {
		WriteJSON(w, http.StatusOK, map[string]any{"documents": docs, "summary": documentsSummary(docs)})
		return
	}
	WriteJSON(w, http.StatusOK, docs)
}

func (h DocumentHandler) Manual(w http.ResponseWriter, r *http.Request) {
	var req dto.DocumentRequest
	if !Decode(w, r, &req) {
		return
	}
	if !queryIDValido(w, req.BatchID, "batch_id") || !queryIDValido(w, req.FundingSourceID, "funding_source_id") {
		return
	}
	d, err := h.Service.CreateManual(r.Context(), middleware.ActorFrom(r.Context()), docFrom(req))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, enrichDocument(r.Context(), h.Service.Repo, middleware.TenantID(r.Context()), d))
}

func (h DocumentHandler) Upload(w http.ResponseWriter, r *http.Request) {
	// 15 MB per file; allow several files plus form overhead.
	r.Body = http.MaxBytesReader(w, r.Body, 64<<20)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			WriteJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "la subida supera el límite total de 64 MB"})
			return
		}
		WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "no se pudo leer la subida de archivos"})
		return
	}
	// Los temporales del multipart son copias de originales: no quedan en disco.
	defer func() { _ = r.MultipartForm.RemoveAll() }()
	batchID := r.FormValue("batch_id")
	fundingSourceID := r.FormValue("funding_source_id")
	if batchID == "" {
		WriteJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "falta el lote (batch_id) para subir comprobantes"})
		return
	}
	if !queryIDValido(w, batchID, "batch_id") || !queryIDValido(w, fundingSourceID, "funding_source_id") {
		return
	}
	totalFiles := 0
	for _, field := range []string{"files", "file"} {
		totalFiles += len(r.MultipartForm.File[field])
	}
	if totalFiles == 0 {
		WriteJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "no llegó ningún archivo para subir"})
		return
	}
	if totalFiles > 50 {
		WriteJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "sube máximo 50 archivos por vez"})
		return
	}
	var files []apprec.UploadFile
	for _, field := range []string{"files", "file"} {
		for _, fh := range r.MultipartForm.File[field] {
			if fh.Size > 15<<20 {
				WriteJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": fmt.Sprintf("el archivo %s supera el límite de 15 MB", fh.Filename)})
				return
			}
			f, err := fh.Open()
			if err != nil {
				WriteError(w, err)
				return
			}
			data, err := io.ReadAll(io.LimitReader(f, (15<<20)+1))
			_ = f.Close()
			if err != nil {
				WriteError(w, err)
				return
			}
			files = append(files, apprec.UploadFile{Name: fh.Filename, Mime: fh.Header.Get("Content-Type"), Data: data})
		}
	}
	results, err := h.Service.UploadWithFunding(r.Context(), middleware.ActorFrom(r.Context()), batchID, fundingSourceID, files)
	if err != nil {
		WriteError(w, err)
		return
	}
	tenantID := middleware.TenantID(r.Context())
	docs := []rec.Document{}
	errs := []string{}
	// Hallazgos de los archivos rechazados (p. ej. duplicado por hash):
	// errors conserva el texto de siempre y findings trae la referencia
	// estructurada al original (duplicate_of, su lote y su periodo).
	findings := []rec.Finding{}
	existingDups := 0
	var firstErr error
	for i, res := range results {
		if res.Existing && res.Document != nil {
			// Idempotencia: ya estaba registrado (mismo contenido o mismo
			// UUID). No se creó otro asiento ni suma como documento nuevo;
			// se reporta en errors con su hallazgo y referencia al original.
			name := res.Document.FileName
			if i < len(files) && files[i].Name != "" {
				name = files[i].Name
			}
			msg := fmt.Sprintf("el archivo %s ya se había subido antes (mismo contenido o mismo UUID de CFDI); no se guardó otra copia", name)
			if f := duplicateExistingFinding(r.Context(), h.Service.Repo, tenantID, batchID, res.Document); f != nil {
				findings = append(findings, *f)
				if f.DuplicateBatchFolio != "" {
					msg += fmt.Sprintf(". El original está en el lote %s (periodo %s); revísalo ahí", f.DuplicateBatchFolio, f.DuplicatePeriod)
				}
			}
			errs = append(errs, msg)
			existingDups++
			continue
		}
		if res.Err != nil {
			errs = append(errs, res.Err.Error())
			if firstErr == nil {
				firstErr = res.Err
			}
			if i < len(files) {
				if f := duplicateHashFinding(r.Context(), h.Service.Repo, tenantID, batchID, files[i].Data, res.Err); f != nil {
					findings = append(findings, *f)
				}
			}
			continue
		}
		docs = append(docs, *res.Document)
	}
	docs = enrichDocuments(r.Context(), h.Service.Repo, tenantID, docs)
	_ = firstErr // el resumen por archivo viaja en errors, incluso si todos fallaron
	if h.Audit != nil {
		actor := middleware.ActorFrom(r.Context())
		ok, review, dup := 0, 0, 0
		for _, d := range docs {
			switch d.Status {
			case "duplicado":
				dup++
			case "requiere_revision", "pendiente":
				review++
			default:
				ok++
			}
		}
		relation := ""
		for _, d := range docs {
			if relation != "" {
				relation += "; "
			}
			relation += fmt.Sprintf("%s [%s, estado %s, total $%.2f]", d.FileName, d.ID, d.Status, float64(d.TotalCents)/100)
		}
		h.Audit(r.Context(), actor.TenantID, actor.ID, actor.Name, "tickets_digitalizados",
			fmt.Sprintf("%s digitalizó %d ticket(s) en el lote %s: %d leído(s) sin error, %d por revisar, %d duplicado(s), %d error(es) no guardado(s). Relación: %s.", actor.Name, len(docs)+len(errs), batchID, ok, review, dup+existingDups, len(errs)-existingDups, relation))
	}
	status := http.StatusCreated
	if len(errs) > 0 {
		status = http.StatusMultiStatus
	}
	WriteJSON(w, status, map[string]any{"documents": docs, "errors": errs, "findings": findings,
		"summary": map[string]any{"total_leido_sin_duplicados_cents": documentsSummary(docs)["total_sin_duplicados_cents"]}})
}

func (h DocumentHandler) Get(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	tenantID := middleware.TenantID(r.Context())
	d, err := h.Service.Repo.GetDocument(r.Context(), tenantID, id)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, enrichDocument(r.Context(), h.Service.Repo, tenantID, d))
}

// Update corrige datos sin tocar el original. Reglas de esta capa:
//   - Edición material (monto, fecha, RFC, folio/UUID, origen, responsable,
//     forma/método/uso, retenciones, moneda, tipo): exige motivo, reabre la
//     aprobación a pendiente (nadie conserva una aprobación sobre datos que
//     ya cambiaron) y deja auditoría con autor, motivo y antes/después.
//   - SAT, spot-check y custodia (hash, archivo, origen) se conservan: el
//     cliente no los manda y editar no los borra.
//   - Deducible/IVA acreditable se recalculan en el servidor si cambia lo
//     que los determina; estado CFDI y complemento se conservan del
//     servidor, nunca del cuerpo de la petición.
func (h DocumentHandler) Update(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req dto.DocumentRequest
	if !Decode(w, r, &req) {
		return
	}
	if !queryIDValido(w, req.BatchID, "batch_id") || !queryIDValido(w, req.FundingSourceID, "funding_source_id") {
		return
	}
	actor := middleware.ActorFrom(r.Context())
	existing, err := h.Service.Repo.GetDocument(r.Context(), middleware.TenantID(r.Context()), id)
	if err != nil {
		WriteError(w, err)
		return
	}
	if req.BatchID != "" && req.BatchID != existing.BatchID {
		WriteError(w, shared.Conflict("un comprobante no se mueve de lote editándolo; el lote y su periodo se conservan"))
		return
	}
	// Lote/periodo cerrado manda antes que el motivo: en un periodo
	// cerrado no se edita nada, ni pidiendo motivo de corrección.
	if err := h.Service.EnsureBatchOpen(r.Context(), middleware.TenantID(r.Context()), existing.BatchID); err != nil {
		WriteError(w, err)
		return
	}
	d := docFrom(req)
	d.ID = id
	diff := materialDiff(existing, d)
	reason := shared.CleanText(req.Reason, 500)
	if len(diff) > 0 && reason == "" {
		WriteError(w, shared.Validation("escribe el motivo de la corrección: cambiaste datos del comprobante ("+strings.Join(diffLabels(diff), ", ")+") y la aprobación se reabrirá para que el administrador la revise de nuevo"))
		return
	}
	preserveServerFields(existing, d, len(diff) > 0)
	updated, err := h.Service.UpdateDocument(r.Context(), actor, d)
	if err != nil {
		WriteError(w, err)
		return
	}
	// Post-edición en la misma fila ya guardada (con custodia completa):
	// reapertura de aprobación si fue material y confirmación humana de la
	// foto si ese era el único motivo de revisión (las demás compuertas de
	// finalize ya pasaron: duplicado, fondos, aritmética, RFC, fecha).
	needsSave := false
	expectedStatus, expectedApproval, expectedTotal := updated.Status, updated.ApprovalStatus, updated.TotalCents
	if len(diff) > 0 {
		updated.ApprovalStatus = "pendiente"
		updated.RequiresApproval = true
		updated.ApproverID, updated.ApproverName, updated.ApprovedAt = "", "", nil
		updated.ApprovalReason = fmt.Sprintf("Edición material de %s: la aprobación se reabrió y espera decisión del administrador. Motivo: %s", actorName(actor), reason)
		needsSave = true
	}
	fotoConfirmed := false
	if reason != "" && updated.Status == "requiere_revision" && isFotoReviewReason(updated.ReviewReason) {
		// Confirmar la foto contra el original es la decisión humana que
		// la lectura automática (incluso con prompt impreso en el ticket)
		// no puede darse a sí misma: quien subió/capturó no se confirma.
		// Sin autor conocido tampoco se confirma (fail-closed); queda en
		// revisión para el administrador por la bandeja de aprobaciones.
		if actor.ID != "" && existing.CreatedBy != "" && actor.ID != existing.CreatedBy {
			updated.Status = "validado"
			updated.ReviewReason = ""
			needsSave = true
			fotoConfirmed = true
		}
		// Si es quien capturó (o no se conoce el autor), la corrección se
		// guarda pero la foto NO se confirma: sigue en requiere_revision
		// hasta que otra persona la confirme o el administrador apruebe.
	}
	if needsSave {
		var err error
		if repo, ok := h.Service.Repo.(interface {
			UpdateDocumentIfUnchanged(ctx context.Context, d *rec.Document, expectedStatus, expectedApprovalStatus string, expectedTotalCents int64) error
		}); ok {
			err = repo.UpdateDocumentIfUnchanged(r.Context(), updated, expectedStatus, expectedApproval, expectedTotal)
		} else {
			err = h.Service.Repo.UpdateDocument(r.Context(), updated)
		}
		if err != nil {
			WriteError(w, err)
			return
		}
		if fresh, ferr := h.Service.Repo.GetDocument(r.Context(), middleware.TenantID(r.Context()), id); ferr == nil {
			updated = fresh
		}
	}
	if len(diff) > 0 {
		h.auditEdit(r, actor, existing, diff, reason)
	}
	if fotoConfirmed {
		audit := h.Audit
		if audit == nil {
			audit = h.Service.Audit
		}
		if audit != nil {
			audit(r.Context(), middleware.TenantID(r.Context()), actor.ID, actor.Name, "foto_confirmada",
				fmt.Sprintf("%s confirmó contra el original la foto del comprobante %s (%s), capturada por otra persona. Motivo: %s", actorName(actor), existing.ID, labelForAudit(existing), shared.CleanText(reason, 500)))
		}
	}
	WriteJSON(w, http.StatusOK, enrichDocument(r.Context(), h.Service.Repo, middleware.TenantID(r.Context()), updated))
}

func actorName(a apprec.Actor) string {
	if strings.TrimSpace(a.Name) != "" {
		return a.Name
	}
	return "un usuario"
}

// preserveServerFields copia al documento editado todo lo que decide el
// servidor y el cliente no manda, para que el UPDATE no lo borre: estado
// CFDI, complemento, SAT, spot-check, custodia del original y autoría.
// Deducible/IVA solo se conservan si la edición no toca lo que los
// determina; si lo toca, se limpian para que applyAccounting los derive.
func preserveServerFields(existing, d *rec.Document, material bool) {
	d.CFDIStatus = existing.CFDIStatus
	d.CFDIType, d.CFDIRelationType = existing.CFDIType, existing.CFDIRelationType
	d.RelatedUUIDs = existing.RelatedUUIDs
	d.ExtractionProvenance, d.ExtractionRawSnapshot = existing.ExtractionProvenance, existing.ExtractionRawSnapshot
	d.HasPaymentComplement = existing.HasPaymentComplement
	d.PaymentComplementUUID = existing.PaymentComplementUUID
	d.MissingComplement = existing.MissingComplement
	if d.IVACents == 0 && d.IEPSCents == 0 && d.TaxCents == existing.TaxCents {
		d.IVACents, d.IEPSCents = existing.IVACents, existing.IEPSCents
	}
	d.SATCheckedAt, d.SATMessage = existing.SATCheckedAt, existing.SATMessage
	d.FileName, d.Mime, d.SizeBytes = existing.FileName, existing.Mime, existing.SizeBytes
	d.SHA256, d.HasOriginal, d.StoragePath = existing.SHA256, existing.HasOriginal, existing.StoragePath
	d.Origin = existing.Origin
	d.SpotCheckRequired = existing.SpotCheckRequired
	d.SpotCheckedBy, d.SpotCheckedByName = existing.SpotCheckedBy, existing.SpotCheckedByName
	d.SpotCheckedAt, d.SpotCheckVerdict = existing.SpotCheckedAt, existing.SpotCheckVerdict
	d.CreatedBy = existing.CreatedBy
	derivedTouched := material && (d.Kind != "" && d.Kind != existing.Kind ||
		!strings.EqualFold(strings.TrimSpace(d.UUID), strings.TrimSpace(existing.UUID)) ||
		rec.NormalizeRFC(d.ReceiverRFC) != rec.NormalizeRFC(existing.ReceiverRFC) ||
		d.TaxCents != existing.TaxCents || d.IVACents != existing.IVACents || d.IEPSCents != existing.IEPSCents || d.TotalCents != existing.TotalCents ||
		d.RetentionISRCents != existing.RetentionISRCents || d.RetentionIVACents != existing.RetentionIVACents)
	if derivedTouched {
		d.Deductible, d.DeductibleReason = nil, ""
		// La base IVA leída (IVACents, sin IEPS) vive repartida entre
		// acreditable/no acreditable: se conserva entera como no
		// acreditable y applyAccounting la redistribuye según la nueva
		// elegibilidad. Limpiar ambos perdería la base en un CFDI.
		d.CreditableIVACents = 0
		d.PendingCreditableIVACents = 0
		d.NonCreditableIVACents = d.IVACents
		if d.TaxCents != existing.TaxCents && existing.Origin != "cfdi" && d.IVACents == 0 && d.IEPSCents == 0 {
			// Captura manual/ticket sin desglose: la base legada es el
			// impuesto capturado; applyAccounting la toma de TaxCents.
			d.NonCreditableIVACents = 0
		}
	} else {
		d.Deductible, d.DeductibleReason = existing.Deductible, existing.DeductibleReason
		d.CreditableIVACents, d.NonCreditableIVACents, d.PendingCreditableIVACents = existing.CreditableIVACents, existing.NonCreditableIVACents, existing.PendingCreditableIVACents
	}
}

type fieldDiff struct{ label, before, after string }

func diffLabels(diff []fieldDiff) []string {
	out := make([]string, 0, len(diff))
	for _, f := range diff {
		out = append(out, f.label)
	}
	return out
}

func issuedAtText(d *rec.Document) string {
	if d.IssuedAt == nil {
		return ""
	}
	return strings.TrimSpace(*d.IssuedAt)
}

// materialDiff compara lo capturado contra lo guardado en los campos que
// cambian el gasto o su lectura fiscal. Categoría, descripción, cuenta y
// centro de costo son clasificación: no reabren aprobación.
func materialDiff(existing, d *rec.Document) []fieldDiff {
	var diff []fieldDiff
	text := func(label, before, after string) {
		if strings.TrimSpace(before) != strings.TrimSpace(after) {
			diff = append(diff, fieldDiff{label, strings.TrimSpace(before), strings.TrimSpace(after)})
		}
	}
	money := func(label string, before, after int64) {
		if before != after {
			diff = append(diff, fieldDiff{label, shared.Cents(before).String(), shared.Cents(after).String()})
		}
	}
	kind := d.Kind
	if kind == "" {
		kind = existing.Kind
	}
	text("tipo", existing.Kind, kind)
	text("emisor", existing.IssuerName, d.IssuerName)
	text("RFC emisor", rec.NormalizeRFC(existing.IssuerRFC), rec.NormalizeRFC(d.IssuerRFC))
	text("RFC receptor", rec.NormalizeRFC(existing.ReceiverRFC), rec.NormalizeRFC(d.ReceiverRFC))
	text("folio", existing.Folio, d.Folio)
	text("UUID", existing.UUID, d.UUID)
	text("fecha", issuedAtText(existing), issuedAtText(d))
	money("subtotal", existing.SubtotalCents, d.SubtotalCents)
	money("impuestos", existing.TaxCents, d.TaxCents)
	if d.IVACents+d.IEPSCents > 0 || existing.IVACents+existing.IEPSCents == 0 {
		money("IVA", existing.IVACents, d.IVACents)
		money("IEPS", existing.IEPSCents, d.IEPSCents)
	}
	money("descuento", existing.DiscountCents, d.DiscountCents)
	money("total", existing.TotalCents, d.TotalCents)
	money("retención ISR", existing.RetentionISRCents, d.RetentionISRCents)
	money("retención IVA", existing.RetentionIVACents, d.RetentionIVACents)
	currency := d.Currency
	if currency == "" {
		currency = existing.Currency
	}
	text("moneda", strings.ToUpper(existing.Currency), strings.ToUpper(currency))
	text("forma de pago", existing.PaymentForm, d.PaymentForm)
	text("método de pago", strings.ToUpper(existing.PaymentMethod), strings.ToUpper(d.PaymentMethod))
	text("uso CFDI", strings.ToUpper(existing.CFDIUse), strings.ToUpper(d.CFDIUse))
	funding := d.FundingSourceID
	if funding == "" {
		funding = existing.FundingSourceID
	}
	text("origen del dinero", existing.FundingSourceID, funding)
	responsible := d.ResponsibleName
	if responsible == "" {
		responsible = existing.ResponsibleName
	}
	text("responsable", existing.ResponsibleName, responsible)
	return diff
}

func (h DocumentHandler) auditEdit(r *http.Request, actor apprec.Actor, existing *rec.Document, diff []fieldDiff, reason string) {
	audit := h.Audit
	if audit == nil {
		audit = h.Service.Audit
	}
	if audit == nil {
		return
	}
	parts := make([]string, 0, len(diff))
	for _, f := range diff {
		before, after := f.before, f.after
		if before == "" {
			before = "(vacío)"
		}
		if after == "" {
			after = "(vacío)"
		}
		parts = append(parts, fmt.Sprintf("%s: %s -> %s", f.label, before, after))
	}
	tenantID := actor.TenantID
	if tenantID == "" {
		tenantID = existing.TenantID
	}
	audit(r.Context(), tenantID, actor.ID, actor.Name, "comprobante_editado_material",
		fmt.Sprintf("%s editó datos materiales del comprobante %s (%s) y la aprobación se reabrió a pendiente. Motivo: %s. Antes/después: %s. El original, su hash, la verificación SAT y la revisión de muestra se conservan.",
			actorName(actor), existing.ID, labelForAudit(existing), reason, strings.Join(parts, "; ")))
}

func labelForAudit(d *rec.Document) string {
	if d.IssuerName != "" {
		return d.IssuerName
	}
	if d.Folio != "" {
		return "folio " + d.Folio
	}
	return d.Kind
}

func isFotoReviewReason(reason string) bool {
	return strings.Contains(reason, "Foto de ticket")
}

func isFundingReviewReason(reason string) bool {
	return strings.HasPrefix(reason, "Sin fondos") || strings.HasPrefix(reason, "Falta elegir el origen")
}

// Reprocess re-reads the stored original (IA/CFDI) without re-uploading,
// so the SHA-256 duplicate guard is not triggered. Tenant comes from JWT.
func (h DocumentHandler) Reprocess(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	res, err := h.Service.ReprocessDocument(r.Context(), middleware.ActorFrom(r.Context()), id)
	if err != nil {
		WriteError(w, err)
		return
	}
	if res != nil {
		res.Document = enrichDocument(r.Context(), h.Service.Repo, middleware.TenantID(r.Context()), res.Document)
	}
	WriteJSON(w, http.StatusOK, res)
}

// auditOriginalNoEncontrado deja constancia, en la empresa del actor, de un
// intento de ver el original de un comprobante que no existe en su empresa
// (puede ser de otra: la respuesta sigue siendo el 404 genérico, sin
// filtrar si existe). Solo original/preview: es el archivo en custodia.
func (h DocumentHandler) auditOriginalNoEncontrado(r *http.Request, id string) {
	if h.Audit == nil {
		return
	}
	actor := middleware.ActorFrom(r.Context())
	if actor.TenantID == "" {
		return
	}
	h.Audit(r.Context(), actor.TenantID, actor.ID, actor.Name, "acceso_original_no_encontrado",
		fmt.Sprintf("%s intentó ver el original del comprobante %s, que no existe en su empresa; fue rechazado.", actor.Name, id))
}

// Original serves the untouched original bytes to an authenticated user of
// the same tenant.
func (h DocumentHandler) Original(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	d, err := h.Service.Repo.GetDocument(r.Context(), middleware.TenantID(r.Context()), id)
	if err != nil {
		if errors.Is(err, shared.ErrNotFound) {
			h.auditOriginalNoEncontrado(r, id)
		}
		WriteError(w, err)
		return
	}
	if d.StoragePath == "" {
		WriteError(w, shared.NotFound("este comprobante no tiene archivo original"))
		return
	}
	data, err := h.Storage.Read(r.Context(), d.StoragePath)
	if err != nil {
		if errors.Is(err, shared.ErrNotFound) {
			WriteError(w, shared.NotFound("el archivo original ya no está en el almacenamiento"))
			return
		}
		WriteError(w, err)
		return
	}
	// El tipo se decide por extensión permitida, nunca por lo que diga el cliente.
	mime := map[string]string{
		".xml": "application/xml", ".pdf": "application/pdf", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
		".png": "image/png", ".webp": "image/webp", ".heic": "image/heic", ".heif": "image/heif",
		".avif": "image/avif", ".tif": "image/tiff", ".tiff": "image/tiff", ".bmp": "image/bmp", ".gif": "image/gif",
	}[strings.ToLower(filepath.Ext(d.FileName))]
	if mime == "" {
		mime = "application/octet-stream"
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, storage.SafeName(d.FileName)))
	w.Header().Set("Content-Length", fmt.Sprint(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// Preview serves a JPEG copy for display when the browser cannot show the
// original format (HEIC/HEIF/AVIF/TIFF/BMP/GIF/WEBP/PDF). Original untouched.
func (h DocumentHandler) Preview(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	d, err := h.Service.Repo.GetDocument(r.Context(), middleware.TenantID(r.Context()), id)
	if err != nil {
		if errors.Is(err, shared.ErrNotFound) {
			h.auditOriginalNoEncontrado(r, id)
		}
		WriteError(w, err)
		return
	}
	if d.StoragePath == "" {
		WriteError(w, shared.NotFound("este comprobante no tiene archivo original"))
		return
	}
	data, err := h.Storage.Read(r.Context(), d.StoragePath)
	if err != nil {
		WriteError(w, err)
		return
	}
	ext := strings.ToLower(filepath.Ext(d.FileName))
	// Solo imagen/PDF entra a la vista previa: XML/SVG/XHTML/texto y
	// cualquier otro tipo se rechaza 415 antes de ConvertToJPEG; esos
	// archivos se consultan desde el original intacto, nunca convertidos.
	switch ext {
	case ".jpg", ".jpeg", ".png", ".heic", ".heif", ".avif", ".tif", ".tiff", ".bmp", ".gif", ".webp", ".pdf":
	default:
		WriteJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "la vista previa solo es para imágenes y PDF; este archivo se consulta desde el original"})
		return
	}
	if ext != ".jpg" && ext != ".jpeg" && ext != ".png" {
		converted, err := ai.ConvertToJPEG(r.Context(), ext, data)
		if err != nil {
			WriteError(w, err)
			return
		}
		data = converted
		d.Mime = "image/jpeg"
	}
	previewMime := "image/jpeg"
	if ext == ".png" {
		previewMime = "image/png"
	}
	w.Header().Set("Content-Type", previewMime)
	w.Header().Set("Content-Disposition", "inline")
	w.Header().Set("Content-Length", fmt.Sprint(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// Approval: solo el administrador aprueba o rechaza, con motivo
// obligatorio (nadie aprueba lo suyo; contador no decide). Antes de
// decidir se revalida el comprobante de AHORA, no el que se vio en
// pantalla: ya decidido, cancelado, duplicado, en revisión por otro
// motivo, RFC receptor distinto, aritmética, fondos/beneficiario (en el
// servicio) y la foto de lo que el administrador vio (expected_*).
func (h DocumentHandler) Approval(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req dto.ApprovalRequest
	if !Decode(w, r, &req) {
		return
	}
	d, err := h.DecideApproval(r.Context(), middleware.ActorFrom(r.Context()), id, req)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, enrichDocument(r.Context(), h.Service.Repo, middleware.TenantID(r.Context()), d))
}

// DecideApproval es la decisión individual completa (periodo, guardas,
// servicio y ajuste foto/fondos). La usa el endpoint de siempre y, fila
// por fila, el lote seguro: el lote no tiene guardas propias más flojas.
func (h DocumentHandler) DecideApproval(ctx context.Context, actor apprec.Actor, id string, req dto.ApprovalRequest) (*rec.Document, error) {
	// Lote/periodo cerrado manda antes que motivo y guardas: tampoco se
	// aprueba/rechaza dentro de un periodo cerrado.
	current, err := h.Service.Repo.GetDocument(ctx, actor.TenantID, id)
	if err != nil {
		return nil, err
	}
	if err := h.Service.EnsureBatchOpen(ctx, actor.TenantID, current.BatchID); err != nil {
		return nil, err
	}
	before, err := h.approvalGuard(ctx, actor, id, req)
	if err != nil {
		return nil, err
	}
	d, err := h.Service.ApproveDocument(ctx, actor, id, req.Decision, req.Reason)
	if err != nil {
		return nil, err
	}
	// Si el único motivo de revisión era la foto por confirmar o los
	// fondos (ya revalidados al aprobar), el gasto aprobado no queda
	// atrapado en requiere_revision: pasa a validado.
	if strings.EqualFold(strings.TrimSpace(req.Decision), "aprobado") && before != nil &&
		d.Status == "requiere_revision" &&
		(isFotoReviewReason(before.ReviewReason) || isFundingReviewReason(before.ReviewReason)) {
		d.Status = "validado"
		d.ReviewReason = ""
		if err := h.Service.Repo.UpdateDocument(ctx, d); err == nil {
			if fresh, ferr := h.Service.Repo.GetDocument(ctx, actor.TenantID, id); ferr == nil {
				d = fresh
			}
		}
	}
	return d, nil
}

// approvalGuard revalida antes de decidir. Si el rol no es administrador
// no se adelanta nada: el servicio responde el 403 de siempre. Devuelve
// el comprobante previo (nil si no aplica) para el ajuste posterior.
func (h DocumentHandler) approvalGuard(ctx context.Context, actor apprec.Actor, id string, req dto.ApprovalRequest) (*rec.Document, error) {
	if actor.Role != "" && actor.Role != "admin" {
		return nil, nil
	}
	d, err := h.Service.Repo.GetDocument(ctx, actor.TenantID, id)
	if err != nil {
		return nil, err
	}
	if err := checkExpected(d, req); err != nil {
		return nil, err
	}
	decision := strings.ToLower(strings.TrimSpace(req.Decision))
	if decision != "aprobado" && decision != "rechazado" {
		return d, nil // el servicio valida decisión y motivo
	}
	if d.ApproverID != "" && (d.ApprovalStatus == "aprobado" || d.ApprovalStatus == "rechazado") {
		return nil, shared.Conflict(fmt.Sprintf("ese gasto ya fue decidido (%s por %s); no se decide dos veces. Si los datos están mal, una edición material con motivo reabre la aprobación", d.ApprovalStatus, d.ApproverName))
	}
	if actor.ID != "" && d.CreatedBy != "" && d.CreatedBy == actor.ID {
		return nil, shared.Validation("no puedes aprobar un gasto que tú mismo capturaste; lo decide otro administrador")
	}
	if decision != "aprobado" {
		return d, nil // rechazar con motivo siempre se puede (salvo conciliado, en el servicio)
	}
	switch {
	case d.Status == "duplicado" || (d.DuplicateOf != nil && *d.DuplicateOf != ""):
		return nil, shared.Validation("ese comprobante es duplicado y no se aprueba; se decide en «No es duplicado» o se aprueba el original")
	case d.CFDIStatus == "cancelado" || d.CFDIStatus == "no_encontrado":
		return nil, shared.Validation("ese CFDI está " + d.CFDIStatus + " ante el SAT; no se aprueba un gasto así, recházalo con motivo o pide la refacturación")
	case d.TotalCents <= 0:
		return nil, shared.Validation("ese comprobante no tiene total capturado; corrígelo contra el original antes de aprobarlo")
	case d.SpotCheckVerdict == "incorrecto":
		return nil, shared.Validation("la revisión de muestra marcó la lectura como incorrecta; corrige los datos contra el original antes de aprobarlo")
	}
	if reason := rec.ArithmeticGateWithRetentions(d.SubtotalCents, d.TaxCents, d.DiscountCents, d.RetentionISRCents, d.RetentionIVACents, d.TotalCents); reason != "" {
		return nil, shared.Validation("no se aprueba con la aritmética sin cuadrar: " + reason)
	}
	if d.IssuerRFC != "" && !rec.ValidRFC(d.IssuerRFC) {
		return nil, shared.Validation("el RFC del emisor no tiene un formato válido; corrígelo contra el original antes de aprobar")
	}
	if d.ReceiverRFC != "" && !rec.ValidRFC(d.ReceiverRFC) {
		return nil, shared.Validation("el RFC del receptor no tiene un formato válido; corrígelo contra el original antes de aprobar")
	}
	// RFC receptor contra el de la empresa (beneficiario fiscal): un CFDI
	// a nombre de otra empresa no se aprueba como gasto deducible propio.
	if h.Service.Tenants != nil && (d.Kind == "cfdi" || d.UUID != "") && d.ReceiverRFC != "" {
		if t, terr := h.Service.Tenants.GetByID(ctx, actor.TenantID); terr == nil && t != nil && t.RFC != "" &&
			rec.NormalizeRFC(d.ReceiverRFC) != rec.NormalizeRFC(t.RFC) {
			return nil, shared.Validation(fmt.Sprintf("el RFC receptor del CFDI (%s) no es el de la empresa (%s); no se aprueba hasta corregirlo o pedir refacturación", rec.NormalizeRFC(d.ReceiverRFC), rec.NormalizeRFC(t.RFC)))
		}
	}
	if d.Status == "requiere_revision" {
		reason := d.ReviewReason
		allowed := strings.Contains(reason, "extemporáneo") || strings.Contains(reason, "ejercicio anterior") ||
			isFotoReviewReason(reason) || isFundingReviewReason(reason) ||
			strings.Contains(reason, "Factura PDF") || strings.Contains(reason, "sin XML CFDI") ||
			strings.Contains(reason, "capturado a mano sin XML")
		if !allowed {
			return nil, shared.Validation("ese comprobante requiere revisión y no se aprueba hasta resolverla: " + reason)
		}
	}
	// Fondos, beneficiario del anticipo, moneda y fuente activa los
	// revalida ApproveDocument contra los saldos de ahora.
	return d, nil
}

// checkExpected compara la foto que vio quien decide contra el estado
// actual: si cambió el total o el estado de aprobación, 409 y recargar.
func checkExpected(d *rec.Document, req dto.ApprovalRequest) error {
	if req.ExpectedTotalCents != nil && *req.ExpectedTotalCents != d.TotalCents {
		return shared.Conflict(fmt.Sprintf("el comprobante cambió mientras decidías (total ahora %s); recarga la pantalla y revisa los datos nuevos antes de decidir", shared.Cents(d.TotalCents)))
	}
	if exp := strings.ToLower(strings.TrimSpace(req.ExpectedApprovalStatus)); exp != "" && exp != d.ApprovalStatus {
		return shared.Conflict("ese gasto ya no está en el estado que viste (" + d.ApprovalStatus + "); recarga la bandeja antes de decidir")
	}
	return nil
}

// RequestNotDuplicate: marca un duplicado como posible falso positivo con
// motivo obligatorio. Sigue fuera de totales hasta que el administrador decida.
func (h DocumentHandler) RequestNotDuplicate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req dto.ReasonRequest
	if !Decode(w, r, &req) {
		return
	}
	if _, err := h.Service.RequestNotDuplicate(r.Context(), middleware.ActorFrom(r.Context()), id, req.Reason); err != nil {
		WriteError(w, err)
		return
	}
	d, err := h.Service.Repo.GetDocument(r.Context(), middleware.TenantID(r.Context()), id)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, enrichDocument(r.Context(), h.Service.Repo, middleware.TenantID(r.Context()), d))
}

// DecideNotDuplicate: solo el administrador (nunca quien solicitó) aprueba o
// rechaza con motivo. Al aprobar regresa a la tabla principal sumando.
func (h DocumentHandler) DecideNotDuplicate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req dto.ApprovalRequest
	if !Decode(w, r, &req) {
		return
	}
	if current, gerr := h.Service.Repo.GetDocument(r.Context(), middleware.TenantID(r.Context()), id); gerr == nil {
		if err := checkExpected(current, req); err != nil {
			WriteError(w, err)
			return
		}
	}
	d, _, err := h.Service.DecideNotDuplicate(r.Context(), middleware.ActorFrom(r.Context()), id, req.Decision, req.Reason)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, enrichDocument(r.Context(), h.Service.Repo, middleware.TenantID(r.Context()), d))
}

func (h DocumentHandler) VerifySAT(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	d, err := h.Service.VerifySAT(r.Context(), middleware.ActorFrom(r.Context()), id)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, enrichDocument(r.Context(), h.Service.Repo, middleware.TenantID(r.Context()), d))
}

// SpotCheck firma el veredicto de la muestra del 5% (quien revisa sale del token).
func (h DocumentHandler) SpotCheck(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Verdict string `json:"verdict"`
	}
	if !Decode(w, r, &req) {
		return
	}
	d, err := h.Service.SpotCheck(r.Context(), middleware.ActorFrom(r.Context()), id, req.Verdict)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, enrichDocument(r.Context(), h.Service.Repo, middleware.TenantID(r.Context()), d))
}

// CustodyReport es el informe de cierre mensual con cadena de custodia.
func (h DocumentHandler) CustodyReport(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	rep, err := h.Service.CustodyReport(r.Context(), middleware.ActorFrom(r.Context()), id)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, rep)
}

// documentsSummary suma en el backend (centavos enteros) lo que el front
// antes sumaba en el navegador. Duplicado definido = status duplicado o
// duplicate_of; no suma. total_por_estado_cents permite filtrar por estado
// en presentación sin recalcular dinero.
func documentsSummary(docs []rec.Document) map[string]any {
	var total int64
	porEstado := map[string]int64{}
	originales, duplicados := 0, 0
	for _, d := range docs {
		if d.Status == "duplicado" || (d.DuplicateOf != nil && *d.DuplicateOf != "") {
			duplicados++
			continue
		}
		originales++
		if d.CFDIStatus == "cancelado" || (d.CFDIType != "" && d.CFDIType != "I") {
			continue // visible en su fila, fuera del total principal
		}
		total += d.TotalCents
		porEstado[d.Status] += d.TotalCents
	}
	return map[string]any{
		"total_sin_duplicados_cents": total,
		"total_por_estado_cents":     porEstado,
		"originales":                 originales,
		"duplicados":                 duplicados,
	}
}
