package handlers

import (
	"crypto/subtle"
	"io"
	"net/http"
	"strings"

	apprec "expense-reconciler-go/internal/application/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

// InboundHandler recibe comprobantes reenviados por correo (webhook/bridge
// IMAP) cuando INBOUND_EMAIL_SECRET está configurado. Apagado por defecto.
type InboundHandler struct {
	Secret  string
	Service apprec.IngestionService
}

func (h InboundHandler) ReceiveEmail(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(h.Secret) == "" {
		WriteError(w, shared.NotFound("buzón de correo no configurado"))
		return
	}
	got := r.Header.Get("X-Inbound-Secret")
	if subtle.ConstantTimeCompare([]byte(got), []byte(h.Secret)) != 1 {
		WriteError(w, shared.ErrUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 25<<20)
	if err := r.ParseMultipartForm(25 << 20); err != nil {
		WriteError(w, shared.Validation("adjunto demasiado grande o formulario inválido"))
		return
	}
	tenantID := strings.TrimSpace(r.FormValue("tenant_id"))
	batchID := strings.TrimSpace(r.FormValue("batch_id"))
	if tenantID == "" || batchID == "" {
		WriteError(w, shared.Validation("faltan tenant_id y batch_id"))
		return
	}
	fundingSourceID := strings.TrimSpace(r.FormValue("funding_source_id"))
	fhs := r.MultipartForm.File["files"]
	if len(fhs) == 0 {
		WriteError(w, shared.Validation("no se recibieron archivos adjuntos en files"))
		return
	}
	var files []apprec.UploadFile
	for _, fh := range fhs {
		f, err := fh.Open()
		if err != nil {
			WriteError(w, err)
			return
		}
		data, err := io.ReadAll(io.LimitReader(f, 20<<20))
		f.Close()
		if err != nil {
			WriteError(w, err)
			return
		}
		files = append(files, apprec.UploadFile{
			Name: fh.Filename,
			Mime: fh.Header.Get("Content-Type"),
			Data: data,
		})
	}
	actor := apprec.Actor{
		TenantID: tenantID,
		Name:     "Buzón de correo",
		Role:     "digitalizador",
	}
	results, err := h.Service.UploadWithFunding(r.Context(), actor, batchID, fundingSourceID, files)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{"results": results})
}
