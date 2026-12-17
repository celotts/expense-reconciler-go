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
		BatchID: req.BatchID, Kind: req.Kind, IssuerRFC: req.IssuerRFC, IssuerName: req.IssuerName,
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
	items, err := h.Service.Repo.ListDocuments(r.Context(), middleware.TenantID(r.Context()), q.Get("batch_id"), q.Get("status"), q.Get("q"))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, items)
}

func (h DocumentHandler) Manual(w http.ResponseWriter, r *http.Request) {
	var req dto.DocumentRequest
	if !Decode(w, r, &req) {
		return
	}
	d, err := h.Service.CreateManual(r.Context(), middleware.ActorFrom(r.Context()), docFrom(req))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, d)
}

func (h DocumentHandler) Upload(w http.ResponseWriter, r *http.Request) {
	// 15 MB per file; allow several files plus form overhead.
	r.Body = http.MaxBytesReader(w, r.Body, 64<<20)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "no se pudo leer la subida de archivos"})
		return
	}
	batchID := r.FormValue("batch_id")
	if batchID == "" {
		WriteJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "falta el lote (batch_id) para subir comprobantes"})
		return
	}
	totalFiles := 0
	for _, field := range []string{"files", "file"} {
		totalFiles += len(r.MultipartForm.File[field])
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
	results, err := h.Service.Upload(r.Context(), middleware.ActorFrom(r.Context()), batchID, files)
	if err != nil {
		WriteError(w, err)
		return
	}
	docs := []rec.Document{}
	errs := []string{}
	var firstErr error
	for _, res := range results {
		if res.Err != nil {
			errs = append(errs, res.Err.Error())
			if firstErr == nil {
				firstErr = res.Err
			}
			continue
		}
		docs = append(docs, *res.Document)
	}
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
	WriteJSON(w, status, map[string]any{"documents": docs, "errors": errs})
}

func (h DocumentHandler) Get(w http.ResponseWriter, r *http.Request) {
	d, err := h.Service.Repo.GetDocument(r.Context(), middleware.TenantID(r.Context()), r.PathValue("id"))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, d)
}

func (h DocumentHandler) Update(w http.ResponseWriter, r *http.Request) {
	var req dto.DocumentRequest
	if !Decode(w, r, &req) {
		return
	}
	d := docFrom(req)
	d.ID = r.PathValue("id")
	updated, err := h.Service.UpdateDocument(r.Context(), middleware.ActorFrom(r.Context()), d)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, updated)
}

// Reprocess re-reads the stored original (IA/CFDI) without re-uploading,
// so the SHA-256 duplicate guard is not triggered. Tenant comes from JWT.
func (h DocumentHandler) Reprocess(w http.ResponseWriter, r *http.Request) {
	res, err := h.Service.ReprocessDocument(r.Context(), middleware.ActorFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, res)
}

// Original serves the untouched original bytes to an authenticated user of
// the same tenant.
func (h DocumentHandler) Original(w http.ResponseWriter, r *http.Request) {
	d, err := h.Service.Repo.GetDocument(r.Context(), middleware.TenantID(r.Context()), r.PathValue("id"))
	if err != nil {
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
	d, err := h.Service.Repo.GetDocument(r.Context(), middleware.TenantID(r.Context()), r.PathValue("id"))
	if err != nil {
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

// Approval: contador/admin aprueba o rechaza (nadie aprueba lo suyo).
func (h DocumentHandler) Approval(w http.ResponseWriter, r *http.Request) {
	var req dto.ApprovalRequest
	if !Decode(w, r, &req) {
		return
	}
	d, err := h.Service.ApproveDocument(r.Context(), middleware.ActorFrom(r.Context()), r.PathValue("id"), req.Decision, req.Reason)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, d)
}

func (h DocumentHandler) VerifySAT(w http.ResponseWriter, r *http.Request) {
	d, err := h.Service.VerifySAT(r.Context(), middleware.ActorFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, d)
}

// SpotCheck firma el veredicto de la muestra del 5% (quien revisa sale del token).
func (h DocumentHandler) SpotCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Verdict string `json:"verdict"`
	}
	if !Decode(w, r, &req) {
		return
	}
	d, err := h.Service.SpotCheck(r.Context(), middleware.ActorFrom(r.Context()), r.PathValue("id"), req.Verdict)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, d)
}

// CustodyReport es el informe de cierre mensual con cadena de custodia.
func (h DocumentHandler) CustodyReport(w http.ResponseWriter, r *http.Request) {
	rep, err := h.Service.CustodyReport(r.Context(), middleware.ActorFrom(r.Context()), r.PathValue("id"))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, rep)
}
