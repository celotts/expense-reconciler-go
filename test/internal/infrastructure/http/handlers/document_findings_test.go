package handlers_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apprec "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"

	handlers "expense-reconciler-go/internal/infrastructure/http/handlers"
)

// fakeFindingsRepo implementa solo lo que estos handlers tocan; el resto
// de la interfaz queda embebido (nil) y explotaría si alguien lo llama.
type fakeFindingsRepo struct {
	rec.Repository
	batches map[string]rec.Batch
	docs    map[string]rec.Document
}

func newFakeFindingsRepo() *fakeFindingsRepo {
	return &fakeFindingsRepo{
		batches: map[string]rec.Batch{
			"lote-nov":     {ID: "lote-nov", TenantID: "t1", Folio: "LOTE-2026-11-01", PeriodYear: 2026, PeriodMonth: 11, Status: "abierto"},
			"lote-dic":     {ID: "lote-dic", TenantID: "t1", Folio: "LOTE-2026-12-01", PeriodYear: 2026, PeriodMonth: 12, Status: "abierto"},
			"lote-cerrado": {ID: "lote-cerrado", TenantID: "t1", Folio: "LOTE-2026-10-01", PeriodYear: 2026, PeriodMonth: 10, Status: "cerrado"},
		},
		docs: map[string]rec.Document{},
	}
}

func (f *fakeFindingsRepo) GetBatch(_ context.Context, _, id string) (*rec.Batch, error) {
	b, ok := f.batches[id]
	if !ok {
		return nil, shared.ErrNotFound
	}
	return &b, nil
}
func (f *fakeFindingsRepo) ListBatches(_ context.Context, _ string) ([]rec.Batch, error) {
	out := []rec.Batch{}
	for _, b := range f.batches {
		out = append(out, b)
	}
	return out, nil
}
func (f *fakeFindingsRepo) GetDocument(_ context.Context, tenantID, id string) (*rec.Document, error) {
	d, ok := f.docs[id]
	if !ok || (tenantID != "" && d.TenantID != "" && d.TenantID != tenantID) {
		return nil, shared.ErrNotFound
	}
	return &d, nil
}
func (f *fakeFindingsRepo) ListDocuments(_ context.Context, _, _, _, _ string) ([]rec.Document, error) {
	out := []rec.Document{}
	for _, d := range f.docs {
		out = append(out, d)
	}
	return out, nil
}
func (f *fakeFindingsRepo) CreateDocument(_ context.Context, d *rec.Document) error {
	f.docs[d.ID] = *d
	return nil
}
func (f *fakeFindingsRepo) UpdateDocument(_ context.Context, d *rec.Document) error {
	f.docs[d.ID] = *d
	return nil
}
func (f *fakeFindingsRepo) GetFunding(_ context.Context, tenantID, id string) (*rec.FundingSource, error) {
	return &rec.FundingSource{ID: id, TenantID: tenantID, Name: "Banco principal", Type: "banco", Currency: "MXN", Active: true, DisponibleCents: 100000000}, nil
}
func (f *fakeFindingsRepo) FindDuplicateContent(_ context.Context, _ *rec.Document) (*rec.Document, error) {
	return nil, shared.ErrNotFound
}
func (f *fakeFindingsRepo) FindBySHA256(_ context.Context, _, sha string) (*rec.Document, error) {
	for _, d := range f.docs {
		if d.SHA256 == sha {
			found := d
			return &found, nil
		}
	}
	return nil, shared.ErrNotFound
}

func findingsHandler(repo *fakeFindingsRepo) handlers.DocumentHandler {
	return handlers.DocumentHandler{Service: apprec.IngestionService{Repo: repo}}
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("respuesta no es JSON objeto: %v (%s)", err, rec.Body.String())
	}
	return body
}

func findingCodes(body map[string]any) []string {
	codes := []string{}
	raw, _ := body["findings"].([]any)
	for _, item := range raw {
		if m, ok := item.(map[string]any); ok {
			if code, _ := m["code"].(string); code != "" {
				codes = append(codes, code)
			}
		}
	}
	return codes
}

// Llamar la API directo no mete un extemporáneo en silencio: la respuesta
// trae el hallazgo y la aprobación queda pendiente.
func TestManualExtemporaneoTraeHallazgoYAprobacionPendiente(t *testing.T) {
	repo := newFakeFindingsRepo()
	h := findingsHandler(repo)
	payload := `{"batch_id":"lote-dic","kind":"manual","issuer_name":"Proveedor SA","issued_at":"2026-11-15","subtotal_cents":10000,"total_cents":10000}`
	req := httptest.NewRequest(http.MethodPost, "/api/documents/manual", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	h.Manual(recorder, req)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("manual extemporáneo: código %d, cuerpo %s", recorder.Code, recorder.Body.String())
	}
	body := decodeBody(t, recorder)
	if body["extemporaneous"] != true {
		t.Fatalf("extemporaneous debe ser true: %v", body)
	}
	if body["approval_status"] != "pendiente" || body["requires_approval"] != true {
		t.Fatalf("extemporáneo debe quedar con aprobación pendiente: approval_status=%v requires_approval=%v", body["approval_status"], body["requires_approval"])
	}
	if body["batch_folio"] != "LOTE-2026-12-01" {
		t.Fatalf("batch_folio incorrecto: %v", body["batch_folio"])
	}
	found := false
	for _, code := range findingCodes(body) {
		if strings.Contains(strings.ToUpper(code), "EXTEMPOR") {
			found = true
		}
	}
	if !found {
		t.Fatalf("findings debe traer el hallazgo de extemporáneo: %v", body["findings"])
	}
}

// Duplicado por hash en subida: errors conserva el texto y findings trae
// la referencia al original (duplicate_of, su lote y su periodo).
func TestUploadDuplicadoPorHashTraeReferencia(t *testing.T) {
	repo := newFakeFindingsRepo()
	data := []byte("<Comprobante>ticket</Comprobante>")
	sum := sha256.Sum256(data)
	issued := "2026-11-15"
	repo.docs["doc-original"] = rec.Document{
		ID: "doc-original", TenantID: "t1", BatchID: "lote-nov", Kind: "ticket", Status: "validado",
		IssuedAt: &issued, TotalCents: 10000, SHA256: hex.EncodeToString(sum[:]),
		AccountingPeriodYear: 2026, AccountingPeriodMonth: 11,
	}
	h := findingsHandler(repo)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("batch_id", "lote-dic")
	part, err := mw.CreateFormFile("files", "ticket.xml")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(data)
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/documents/upload", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	recorder := httptest.NewRecorder()
	h.Upload(recorder, req)
	body := decodeBody(t, recorder)
	errs, _ := body["errors"].([]any)
	if len(errs) != 1 {
		t.Fatalf("errors debe conservar el texto del duplicado: %v (código %d)", body, recorder.Code)
	}
	raw, _ := body["findings"].([]any)
	if len(raw) != 1 {
		t.Fatalf("findings debe traer un hallazgo DUPLICADO: %v", body["findings"])
	}
	finding, _ := raw[0].(map[string]any)
	if finding["code"] != "DUPLICADO" || finding["duplicate_of"] != "doc-original" {
		t.Fatalf("hallazgo duplicado sin referencia: %v", finding)
	}
	if finding["duplicate_batch_folio"] != "LOTE-2026-11-01" || finding["duplicate_period"] != "2026-11" {
		t.Fatalf("hallazgo duplicado sin lote/periodo del original: %v", finding)
	}
	if finding["processing_period"] != "2026-12" {
		t.Fatalf("processing_period debe ser el periodo del lote destino: %v", finding)
	}
}

// En la lista, un duplicado ya guardado también trae su referencia resuelta.
func TestListaDuplicadoResuelveLoteOriginal(t *testing.T) {
	repo := newFakeFindingsRepo()
	originalID := "doc-original"
	repo.docs[originalID] = rec.Document{ID: originalID, TenantID: "t1", BatchID: "lote-nov", Kind: "ticket", Status: "validado", TotalCents: 10000}
	repo.docs["doc-dup"] = rec.Document{ID: "doc-dup", TenantID: "t1", BatchID: "lote-dic", Kind: "ticket", Status: "duplicado", TotalCents: 10000, DuplicateOf: &originalID}
	h := findingsHandler(repo)
	recorder := httptest.NewRecorder()
	h.List(recorder, httptest.NewRequest(http.MethodGet, "/api/documents", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("lista: código %d, cuerpo %s", recorder.Code, recorder.Body.String())
	}
	var items []map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &items); err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item["id"] != "doc-dup" {
			continue
		}
		if item["batch_folio"] != "LOTE-2026-12-01" {
			t.Fatalf("batch_folio del duplicado incorrecto: %v", item)
		}
		raw, _ := item["findings"].([]any)
		for _, entry := range raw {
			finding, _ := entry.(map[string]any)
			if finding["code"] == "DUPLICADO" {
				if finding["duplicate_of"] != originalID || finding["duplicate_batch_folio"] != "LOTE-2026-11-01" || finding["duplicate_period"] != "2026-11" {
					t.Fatalf("referencia del duplicado incompleta: %v", finding)
				}
				return
			}
		}
		t.Fatalf("el duplicado no trae hallazgo DUPLICADO: %v", item["findings"])
	}
	t.Fatal("no vino doc-dup en la lista")
}

// Un original de otra empresa no debe verse en la referencia.
func TestEnrichNoExponeOriginalDeOtroTenant(t *testing.T) {
	repo := newFakeFindingsRepo()
	originalID := "doc-ajeno"
	repo.docs[originalID] = rec.Document{ID: originalID, TenantID: "otra-empresa", BatchID: "lote-nov", Kind: "ticket", Status: "validado", TotalCents: 10000}
	docs := handlers.EnrichDocuments(context.Background(), repo, "t1", []rec.Document{
		{ID: "doc-dup", TenantID: "t1", BatchID: "lote-dic", Kind: "ticket", Status: "duplicado", TotalCents: 10000, DuplicateOf: &originalID},
	})
	if docs[0].DuplicateOf != nil {
		t.Fatalf("duplicate_of de otro tenant no debe exponerse: %v", *docs[0].DuplicateOf)
	}
	for _, f := range docs[0].Findings {
		if f.DuplicateOf != "" || f.DuplicateBatchFolio != "" || f.DuplicatePeriod != "" {
			t.Fatalf("hallazgo con referencia ajena: %+v", f)
		}
	}
}

// Lote cerrado rechaza subida, edición y aprobación.
func TestLoteCerradoRechazaSubidaEdicionYAprobacion(t *testing.T) {
	repo := newFakeFindingsRepo()
	repo.docs["doc-cerrado"] = rec.Document{ID: "doc-cerrado", TenantID: "t1", BatchID: "lote-cerrado", Kind: "manual", Status: "validado", TotalCents: 10000, ApprovalStatus: "pendiente", RequiresApproval: true}
	h := findingsHandler(repo)

	// Subida a lote cerrado.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("batch_id", "lote-cerrado")
	part, err := mw.CreateFormFile("files", "ticket.xml")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("<Comprobante>ticket</Comprobante>"))
	_ = mw.Close()
	uploadReq := httptest.NewRequest(http.MethodPost, "/api/documents/upload", &buf)
	uploadReq.Header.Set("Content-Type", mw.FormDataContentType())
	uploadRec := httptest.NewRecorder()
	h.Upload(uploadRec, uploadReq)
	if uploadRec.Code != http.StatusConflict {
		t.Fatalf("subida a lote cerrado: código %d, cuerpo %s", uploadRec.Code, uploadRec.Body.String())
	}

	// Edición en lote cerrado.
	editReq := httptest.NewRequest(http.MethodPut, "/api/documents/doc-cerrado", strings.NewReader(`{"kind":"manual","total_cents":10000,"subtotal_cents":10000}`))
	editReq.Header.Set("Content-Type", "application/json")
	editReq.SetPathValue("id", "doc-cerrado")
	editRec := httptest.NewRecorder()
	h.Update(editRec, editReq)
	if editRec.Code != http.StatusConflict {
		t.Fatalf("edición en lote cerrado: código %d, cuerpo %s", editRec.Code, editRec.Body.String())
	}

	// Aprobación en lote cerrado.
	approvalReq := httptest.NewRequest(http.MethodPost, "/api/documents/doc-cerrado/approval", strings.NewReader(`{"decision":"aprobado"}`))
	approvalReq.Header.Set("Content-Type", "application/json")
	approvalReq.SetPathValue("id", "doc-cerrado")
	approvalRec := httptest.NewRecorder()
	h.Approval(approvalRec, approvalReq)
	if approvalRec.Code != http.StatusConflict {
		t.Fatalf("aprobación en lote cerrado: código %d, cuerpo %s", approvalRec.Code, approvalRec.Body.String())
	}
}

// El total sin duplicados lo calcula el backend; el front solo lo pinta.
func TestDocumentsSummaryExcluyeDuplicados(t *testing.T) {
	originalID := "doc-orig"
	summary := handlers.DocumentsSummary([]rec.Document{
		{ID: originalID, Status: "validado", TotalCents: 58000},
		{ID: "doc-dup", Status: "duplicado", TotalCents: 58000, DuplicateOf: &originalID},
		{ID: "doc-rev", Status: "requiere_revision", TotalCents: 15000},
	})
	if summary["total_sin_duplicados_cents"] != int64(73000) {
		t.Fatalf("total sin duplicados = %v, esperado 73000", summary["total_sin_duplicados_cents"])
	}
	porEstado, _ := summary["total_por_estado_cents"].(map[string]int64)
	if porEstado["validado"] != 58000 || porEstado["requiere_revision"] != 15000 {
		t.Fatalf("total por estado incorrecto: %v", porEstado)
	}
	if summary["originales"] != 2 || summary["duplicados"] != 1 {
		t.Fatalf("conteos incorrectos: %v", summary)
	}
}
