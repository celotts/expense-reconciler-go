package reconciliation_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"expense-reconciler-go/internal/application/ports"
	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

type fakeRepo struct {
	rec.Repository
	doc *rec.Document
}

func (f *fakeRepo) GetDocument(_ context.Context, tenantID, id string) (*rec.Document, error) {
	if f.doc == nil || f.doc.TenantID != tenantID || f.doc.ID != id {
		return nil, shared.ErrNotFound
	}
	cp := *f.doc
	return &cp, nil
}
func (f *fakeRepo) UpdateDocument(_ context.Context, d *rec.Document) error {
	if f.doc == nil || f.doc.TenantID != d.TenantID || f.doc.ID != d.ID {
		return shared.ErrNotFound
	}
	cp := *d
	f.doc = &cp
	return nil
}
func (f *fakeRepo) FindDuplicateContent(_ context.Context, _ *rec.Document) (*rec.Document, error) {
	return nil, shared.ErrNotFound
}
func (f *fakeRepo) GetFunding(_ context.Context, tenantID, id string) (*rec.FundingSource, error) {
	return &rec.FundingSource{ID: id, TenantID: tenantID, Name: "Banco principal", Type: "banco", Currency: "MXN", OpeningBalanceCents: 1000000, DisponibleCents: 1000000, Active: true}, nil
}

type fakeStorage struct{ data []byte }

func (f fakeStorage) Save(context.Context, string, string, string, string, []byte) (string, error) {
	return "path", nil
}
func (f fakeStorage) Read(context.Context, string) ([]byte, error) { return f.data, nil }
func (f fakeStorage) Delete(context.Context, string) error         { return nil }

type fakeExtractor struct {
	out *ports.Extracted
	err error
}

func (f fakeExtractor) Extract(context.Context, string, string, []byte) (*ports.Extracted, error) {
	return f.out, f.err
}

func reviewDoc(data []byte) *rec.Document {
	sum := sha256.Sum256(data)
	return &rec.Document{
		ID: "doc1", TenantID: "t1", BatchID: "b1", FundingSourceID: "f1", Kind: "ticket",
		Status: "requiere_revision", IssuerName: "Captura previa", TotalCents: 5000,
		Currency: "MXN", FileName: "ticket.jpg", Mime: "image/jpeg",
		SHA256: hex.EncodeToString(sum[:]), StoragePath: "t1/b1/doc1/ticket.jpg",
		ExtractionStatus: "pendiente",
		ReviewReason:     "No se pudo leer automáticamente; captura los datos del comprobante para validarlo.",
	}
}

func TestReprocessUpdatesWhenReadingBringsTotal(t *testing.T) {
	data := []byte("fake-jpeg")
	repo := &fakeRepo{doc: reviewDoc(data)}
	var audits []string
	svc := appreconciliation.IngestionService{
		Repo: repo, Storage: fakeStorage{data},
		Extractor: fakeExtractor{out: &ports.Extracted{
			Kind: "ticket", IssuerName: "Tienda Demo", IssuerRFC: "ABC010101AA1",
			Folio: "F1", IssuedAt: "2026-01-15", SubtotalCents: 10000, TaxCents: 1600, TotalCents: 11600, Currency: "MXN",
		}},
		Audit: func(_ context.Context, _, _, _, action, summary string) { audits = append(audits, action+": "+summary) },
	}
	res, err := svc.ReprocessDocument(context.Background(), appreconciliation.Actor{ID: "u1", Name: "Carlos", TenantID: "t1"}, "doc1")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Updated || res.Document.Status != "requiere_revision" || res.Document.TotalCents != 11600 || res.Document.IssuerName != "Tienda Demo" {
		t.Fatalf("%+v", res.Document)
	}
	if repo.doc.SHA256 != reviewDoc(data).SHA256 || repo.doc.StoragePath == "" {
		t.Fatal("el original no debe cambiar")
	}
	if len(audits) != 1 || !strings.Contains(audits[0], "comprobante_releido") {
		t.Fatalf("auditoría: %v", audits)
	}
}

func TestReprocessFailureKeepsCapturedData(t *testing.T) {
	data := []byte("fake-jpeg")
	repo := &fakeRepo{doc: reviewDoc(data)}
	svc := appreconciliation.IngestionService{
		Repo: repo, Storage: fakeStorage{data},
		Extractor: fakeExtractor{out: &ports.Extracted{Kind: "ticket", Pending: true, Reason: "No se pudo leer automáticamente; captura los datos del comprobante para validarlo."}},
	}
	res, err := svc.ReprocessDocument(context.Background(), appreconciliation.Actor{ID: "u1", Name: "Carlos", TenantID: "t1"}, "doc1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Updated || res.Document.TotalCents != 5000 || res.Document.IssuerName != "Captura previa" || res.Document.Status != "requiere_revision" {
		t.Fatalf("debió quedar como estaba: %+v", res.Document)
	}
	if !strings.Contains(res.Message, "No se pudo leer") {
		t.Fatalf("motivo claro: %q", res.Message)
	}
}

func TestReprocessCFDIWithoutExtractor(t *testing.T) {
	data := []byte(sampleCFDI)
	doc := reviewDoc(data)
	doc.FileName, doc.Mime, doc.Kind = "factura.xml", "application/xml", "cfdi"
	repo := &fakeRepo{doc: doc}
	svc := appreconciliation.IngestionService{Repo: repo, Storage: fakeStorage{data}, Extractor: fakeExtractor{err: errors.New("sin IA")}}
	res, err := svc.ReprocessDocument(context.Background(), appreconciliation.Actor{ID: "u1", Name: "Carlos", TenantID: "t1"}, "doc1")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Updated || res.Document.TotalCents != 116000 || res.Document.UUID == "" || res.Document.Status != "validado" {
		t.Fatalf("%+v", res.Document)
	}
}

func TestReprocessTenantIsolationAndGuards(t *testing.T) {
	data := []byte("fake-jpeg")
	repo := &fakeRepo{doc: reviewDoc(data)}
	svc := appreconciliation.IngestionService{Repo: repo, Storage: fakeStorage{data}, Extractor: fakeExtractor{}}
	if _, err := svc.ReprocessDocument(context.Background(), appreconciliation.Actor{TenantID: "otra-empresa"}, "doc1"); !errors.Is(err, shared.ErrNotFound) {
		t.Fatalf("tenant ajeno debe dar no encontrado, dio %v", err)
	}
	repo.doc.Status = "conciliado"
	if _, err := svc.ReprocessDocument(context.Background(), appreconciliation.Actor{TenantID: "t1"}, "doc1"); err == nil {
		t.Fatal("conciliado no se debe releer")
	}
	repo.doc.Status = "requiere_revision"
	repo.doc.StoragePath = ""
	if _, err := svc.ReprocessDocument(context.Background(), appreconciliation.Actor{TenantID: "t1"}, "doc1"); err == nil {
		t.Fatal("sin original no se debe releer")
	}
}
