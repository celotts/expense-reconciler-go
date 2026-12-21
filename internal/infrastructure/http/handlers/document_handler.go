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

func docFrom(req dto.DocumentRequest) *rec.Document {
	return &rec.Document{
		BatchID: req.BatchID, FundingSourceID: req.FundingSourceID, Kind: req.Kind, IssuerRFC: req.IssuerRFC, IssuerName: req.IssuerName,
		ReceiverRFC: req.ReceiverRFC, Folio: req.Folio, UUID: req.UUID, IssuedAt: req.IssuedAt,
		SubtotalCents: req.SubtotalCents, TaxCents: req.TaxCents, DiscountCents: req.DiscountCents,
		TotalCents: req.TotalCents, Currency: req.Currency, Category: req.Category, Description: req.Description,
		PaymentForm: req.PaymentForm, PaymentMethod: req.PaymentMethod, CFDIUse: req.CFDIUse, CFDIStatus: req.CFDIStatus,
		HasPaymentComplement: req.HasPaymentComplement, RetentionISRCents: req.RetentionISRCents, RetentionIVACents: req.RetentionIVACents,
		AccountingAccount: req.AccountingAccount, CostCenter: req.CostCenter, Deductible: req.Deductible,
		DeductibleReason: req.DeductibleReason, CreditableIVACents: req.CreditableIVACents,
		NonCreditableIVACents: req.NonCreditableIVACents, ResponsibleName: req.ResponsibleName,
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
	var firstErr error
	for i, res := range results {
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
			fmt.Sprintf("%s digitalizó %d ticket(s) en el lote %s: %d leído(s) sin error, %d por revisar, %d duplicado(s), %d error(es) no guardado(s). Relación: %s.", actor.Name, len(docs)+len(errs), batchID, ok, review, dup, len(errs), relation))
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
	d := docFrom(req)
	d.ID = id
	updated, err := h.Service.UpdateDocument(r.Context(), middleware.ActorFrom(r.Context()), d)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, enrichDocument(r.Context(), h.Service.Repo, middleware.TenantID(r.Context()), updated))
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
// obligatorio (nadie aprueba lo suyo; contador no decide).
func (h DocumentHandler) Approval(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req dto.ApprovalRequest
	if !Decode(w, r, &req) {
		return
	}
	// Lote cerrado = periodo cerrado: tampoco se aprueba/rechaza dentro.
	if err := ensureBatchOpenForDocument(r.Context(), h.Service.Repo, middleware.TenantID(r.Context()), id); err != nil {
		WriteError(w, err)
		return
	}
	d, err := h.Service.ApproveDocument(r.Context(), middleware.ActorFrom(r.Context()), id, req.Decision, req.Reason)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, enrichDocument(r.Context(), h.Service.Repo, middleware.TenantID(r.Context()), d))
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
