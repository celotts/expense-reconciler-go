package handlers_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apprec "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	handlers "expense-reconciler-go/internal/infrastructure/http/handlers"
)

type previewFakeStorage struct {
	data []byte
}

func (s previewFakeStorage) Save(_ context.Context, _, _, _, _ string, _ []byte) (string, error) {
	return "", nil
}
func (s previewFakeStorage) Read(_ context.Context, _ string) ([]byte, error) { return s.data, nil }
func (s previewFakeStorage) Delete(_ context.Context, _ string) error         { return nil }

// Preview es solo imagen/PDF: XML/SVG/XHTML/texto y cualquier otro tipo
// se rechaza 415 antes de ConvertToJPEG (nunca se convierte ni se sirve
// como documento activo); esos archivos van por el original intacto.
func TestPreviewRechazaXMLYNoImagenPDF415(t *testing.T) {
	for _, name := range []string{"cfdi.xml", "logo.svg", "pagina.xhtml", "nota.txt", "pagina.html", "archivo.bin", "sin-extension"} {
		repo := newFakeFindingsRepo()
		repo.docs["doc-preview"] = rec.Document{
			ID: "doc-preview", TenantID: "t1", BatchID: "lote-nov",
			Kind: "ticket", Status: "validado", StoragePath: "x/" + name, FileName: name,
		}
		h := handlers.DocumentHandler{
			Service: apprec.IngestionService{Repo: repo},
			Storage: previewFakeStorage{data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)},
		}
		req := httptest.NewRequest(http.MethodGet, "/api/documents/doc-preview/preview", nil)
		req.Header.Set("Authorization", "Bearer "+qaToken(t, "contador"))
		req.SetPathValue("id", "doc-preview")
		recorder := httptest.NewRecorder()
		qaChain([]string{"contador"}, nil, h.Preview).ServeHTTP(recorder, req)
		if recorder.Code != http.StatusUnsupportedMediaType {
			t.Fatalf("preview %s: código %d cuerpo %s", name, recorder.Code, recorder.Body.String())
		}
		if strings.Contains(recorder.Body.String(), "<script>") {
			t.Fatalf("preview %s: el 415 no debe devolver el contenido activo", name)
		}
	}
}

// Imagen ya mostrable (JPG/PNG) pasa intacta, sin conversión.
func TestPreviewImagenIntacta(t *testing.T) {
	for _, tc := range []struct{ name, mime string }{
		{"ticket.jpg", "image/jpeg"},
		{"ticket.png", "image/png"},
	} {
		data := []byte("bytes-de-imagen")
		repo := newFakeFindingsRepo()
		repo.docs["doc-preview"] = rec.Document{
			ID: "doc-preview", TenantID: "t1", BatchID: "lote-nov",
			Kind: "ticket", Status: "validado", StoragePath: "x/" + tc.name, FileName: tc.name,
		}
		h := handlers.DocumentHandler{
			Service: apprec.IngestionService{Repo: repo},
			Storage: previewFakeStorage{data: data},
		}
		req := httptest.NewRequest(http.MethodGet, "/api/documents/doc-preview/preview", nil)
		req.Header.Set("Authorization", "Bearer "+qaToken(t, "contador"))
		req.SetPathValue("id", "doc-preview")
		recorder := httptest.NewRecorder()
		qaChain([]string{"contador"}, nil, h.Preview).ServeHTTP(recorder, req)
		if recorder.Code != http.StatusOK || recorder.Header().Get("Content-Type") != tc.mime || !bytes.Equal(recorder.Body.Bytes(), data) {
			t.Fatalf("preview %s: código %d tipo %q cuerpo %q", tc.name, recorder.Code, recorder.Header().Get("Content-Type"), recorder.Body.String())
		}
	}
}
