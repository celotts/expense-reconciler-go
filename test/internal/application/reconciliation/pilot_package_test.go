package reconciliation_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"
	"testing"

	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
	"expense-reconciler-go/internal/domain/audit"
	domauth "expense-reconciler-go/internal/domain/auth"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/domain/tenant"
)

type pilotRepo struct {
	rec.Repository
	docs       []rec.Document
	statements []rec.BankStatement
}

func (r pilotRepo) ListBatches(ctx context.Context, tenantID string) ([]rec.Batch, error) {
	return []rec.Batch{{ID: "b1", TenantID: "t1", Folio: "L-1", PeriodYear: 2026, PeriodMonth: 12, Status: "abierto"}}, nil
}
func (r pilotRepo) GetBatch(ctx context.Context, tenantID, id string) (*rec.Batch, error) {
	b := rec.Batch{ID: id, TenantID: tenantID, Folio: "L-1"}
	return &b, nil
}
func (r pilotRepo) ListFunding(ctx context.Context, tenantID string) ([]rec.FundingSource, error) {
	return []rec.FundingSource{{ID: "f1", TenantID: tenantID, Name: "Banco", Type: "banco", Currency: "MXN", Active: true}}, nil
}
func (r pilotRepo) ListDocuments(ctx context.Context, tenantID, batchID, status, q string) ([]rec.Document, error) {
	return r.docs, nil
}
func (r pilotRepo) GetDocument(ctx context.Context, tenantID, id string) (*rec.Document, error) {
	for _, d := range r.docs {
		if d.ID == id && d.TenantID == tenantID {
			dd := d
			return &dd, nil
		}
	}
	return nil, shared.ErrNotFound
}
func (r pilotRepo) ListTransactions(ctx context.Context, tenantID, batchID, status string) ([]rec.BankTransaction, error) {
	return []rec.BankTransaction{{ID: "tx1", TenantID: "t1", BatchID: "b1", TxnDate: "2026-12-05", Description: "CARGO", AmountCents: -11600, Status: "conciliado"}}, nil
}
func (r pilotRepo) GetTransaction(ctx context.Context, tenantID, id string) (*rec.BankTransaction, error) {
	return &rec.BankTransaction{ID: id, TenantID: tenantID, TxnDate: "2026-12-05", AmountCents: -11600}, nil
}
func (r pilotRepo) ListMatches(ctx context.Context, tenantID, batchID string) ([]rec.Match, error) {
	return []rec.Match{{ID: "m1", TenantID: "t1", BatchID: "b1", DocumentID: "d1", BankTransactionID: "tx1", Kind: "manual", DocumentTotalCents: 11600}}, nil
}
func (r pilotRepo) ListAccountingPeriods(ctx context.Context, tenantID string) ([]rec.AccountingPeriod, error) {
	return nil, nil
}
func (r pilotRepo) ListPeriodBalances(ctx context.Context, tenantID, periodID string) ([]rec.PeriodBalance, error) {
	return nil, nil
}
func (r pilotRepo) ListPeriodAdjustments(ctx context.Context, tenantID string, y, m int) ([]rec.PeriodAdjustment, error) {
	return nil, nil
}
func (r pilotRepo) ListBankStatementsForExport(ctx context.Context, tenantID, batchID string) ([]rec.BankStatement, error) {
	return r.statements, nil
}

type pilotStorage struct{ files map[string][]byte }

func (s pilotStorage) Read(ctx context.Context, path string) ([]byte, error) {
	data, ok := s.files[path]
	if !ok {
		return nil, shared.ErrNotFound
	}
	return data, nil
}

type pilotAudit struct{ rows []audit.Log }

func (a pilotAudit) ListForExport(ctx context.Context, tenantID string, limit int) ([]audit.Log, error) {
	return a.rows, nil
}

type pilotUsers struct{ users []domauth.User }

func (u pilotUsers) ListUsers(ctx context.Context, tenantID string) ([]domauth.User, error) {
	return u.users, nil
}

type pilotTenants struct{}

func (pilotTenants) GetByID(ctx context.Context, id string) (*tenant.Tenant, error) {
	return &tenant.Tenant{ID: id, Name: "Empresa Piloto", RFC: "EPI010101AA1"}, nil
}

func pilotSHAHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func pilotService() appreconciliation.PilotPackageService {
	ded := true
	original := []byte("<xml>cfdi original</xml>")
	cancelledOriginal := []byte("<xml>cancelado</xml>")
	statement := []byte("%PDF-estado")
	docs := []rec.Document{
		{ID: "d1", TenantID: "t1", BatchID: "b1", Kind: "cfdi", Status: "conciliado", ApprovalStatus: "aprobado", IssuerName: "Proveedor", Folio: "A1", UUID: "uuid-1", CFDIStatus: "vigente", CFDIType: "I", PaymentMethod: "PUE", SubtotalCents: 10000, IVACents: 1600, TaxCents: 1600, TotalCents: 11600, Deductible: &ded, AccountingAccount: "601-01", FileName: "factura.xml", StoragePath: "t1/b1/d1-factura.xml", SHA256: pilotSHAHex(original), SizeBytes: int64(len(original))},
		{ID: "d2", TenantID: "t1", BatchID: "b1", Kind: "cfdi", Status: "conciliado", ApprovalStatus: "aprobado", IssuerName: "Cancelado SA", Folio: "C1", UUID: "uuid-2", CFDIStatus: "cancelado", CFDIType: "I", TotalCents: 5000, FileName: "cancelado.xml", StoragePath: "t1/b1/d2-cancelado.xml", SHA256: pilotSHAHex(cancelledOriginal), SizeBytes: int64(len(cancelledOriginal))},
		{ID: "d3", TenantID: "OTRA", BatchID: "b1", Status: "validado", IssuerName: "Otra empresa", TotalCents: 99900, FileName: "ajeno.xml", StoragePath: "otra/b1/d3.xml", SHA256: pilotSHAHex([]byte("ajeno")), SizeBytes: 5},
		{ID: "d4", TenantID: "t1", BatchID: "b1", Kind: "manual", Status: "validado", ApprovalStatus: "aprobado", IssuerName: "Manual", TotalCents: 1000},
		{ID: "d5", TenantID: "t1", BatchID: "b1", Kind: "ticket", Status: "validado", ApprovalStatus: "aprobado", IssuerName: "Huella mala", TotalCents: 2000, FileName: "ticket.jpg", StoragePath: "t1/b1/d5-ticket.jpg", SHA256: pilotSHAHex([]byte("esperado")), SizeBytes: 4},
	}
	return appreconciliation.PilotPackageService{
		Repo: pilotRepo{docs: docs, statements: []rec.BankStatement{
			{ID: "s1", TenantID: "t1", BatchID: "b1", FileName: "estado.pdf", StoragePath: "t1/b1/s1-estado.pdf", SHA256: pilotSHAHex(statement), SizeBytes: int64(len(statement))},
		}},
		Storage: pilotStorage{files: map[string][]byte{
			"t1/b1/d1-factura.xml": original, "t1/b1/d2-cancelado.xml": cancelledOriginal,
			"t1/b1/s1-estado.pdf": statement, "t1/b1/d5-ticket.jpg": []byte("malo"),
			"otra/b1/d3.xml": []byte("ajeno"),
		}},
		Audit:   pilotAudit{rows: []audit.Log{{ID: "a1", TenantID: "t1", ActorName: "Admin", Action: "cierre", Summary: "Cerró el lote"}}},
		Users:   pilotUsers{users: []domauth.User{{ID: "u1", TenantID: "t1", Name: "Admin", Email: "admin@piloto.local", Role: "admin", Active: true, PasswordHash: "HASH-SECRETO", MFASecretEnc: "MFA-SECRETO"}}},
		Tenants: pilotTenants{},
		Config:  appreconciliation.PilotConfigSummary{Ambiente: "local"},
	}
}

func pilotUnzipAll(t *testing.T, data []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		out[f.Name] = string(b)
	}
	return out
}

// Paquete completo: originales (incluido el cancelado excluido de totales),
// datos CSV/XLSX, manifiesto con excluidos, huellas; nada de otra empresa,
// sin secretos, y la huella mala queda fuera con motivo e incompleto.
func TestPilotPackageCompletoSinOtraEmpresaNiSecretos(t *testing.T) {
	name, data, summary, err := pilotService().BuildPackage(context.Background(), "t1", "")
	if err != nil {
		t.Fatal(err)
	}
	if name != "salida-empresa-completa" || summary.Documentos != 4 || summary.QueCuentan != 3 {
		t.Fatalf("%s %+v", name, summary)
	}
	if !summary.Incompleto {
		t.Fatalf("huella mala debe marcar incompleto: %+v", summary)
	}
	files := pilotUnzipAll(t, data)
	for _, want := range []string{
		"LEEME-salida.txt", "manifiesto.json", "manifiesto.csv", "SHA256SUMS.txt",
		"datos/comprobantes.csv", "datos/comprobantes.xlsx", "datos/movimientos.csv",
		"datos/conciliacion.csv", "datos/clasificacion-contable.xlsx", "datos/auditoria.csv",
		"datos/empresa-y-usuarios.csv", "datos/checklist-piloto.csv",
		"diagnostico.json", "diagnostico.txt",
		"originales/comprobantes/d1-factura.xml", "originales/comprobantes/d2-cancelado.xml",
		"originales/estados-cuenta/s1-estado.pdf",
	} {
		if _, ok := files[want]; !ok {
			t.Fatalf("falta %s en %v", want, files)
		}
	}
	if _, ok := files["originales/comprobantes/d5-ticket.jpg"]; ok {
		t.Fatal("original con huella mala no debe entregarse como íntegro")
	}
	joined := ""
	for _, content := range files {
		joined += content + "\n"
	}
	for _, banned := range []string{"Otra empresa", "ajeno", "HASH-SECRETO", "MFA-SECRETO", "999.00"} {
		if strings.Contains(joined, banned) {
			t.Fatalf("se filtró %q", banned)
		}
	}
	for _, want := range []string{"cancelado", "no coincide", "sin archivo original", "SHA256SUMS"} {
		if !strings.Contains(files["manifiesto.json"]+files["LEEME-salida.txt"], want) {
			t.Fatalf("manifiesto/leeme sin %q", want)
		}
	}
	// SHA256SUMS cubre el manifiesto y el original.
	if !strings.Contains(files["SHA256SUMS.txt"], "manifiesto.json") ||
		!strings.Contains(files["SHA256SUMS.txt"], pilotSHAHex([]byte("<xml>cfdi original</xml>"))) {
		t.Fatalf("SHA256SUMS incompleto:\n%s", files["SHA256SUMS.txt"])
	}
}

// Lote de otra empresa = no encontrado; límite de tamaño = error claro,
// nunca paquete truncado en silencio.
func TestPilotPackageLoteAjenoYLimite(t *testing.T) {
	if _, _, _, err := pilotService().BuildPackage(context.Background(), "t1", "lote-ajeno"); err == nil {
		t.Fatal("lote inexistente/ajeno debe fallar")
	}
	svc := pilotService()
	svc.Limits = appreconciliation.PilotLimits{MaxOriginalBytes: 10}
	if _, _, _, err := svc.BuildPackage(context.Background(), "t1", ""); err == nil ||
		!strings.Contains(err.Error(), "exporta por lote") {
		t.Fatalf("límite debe explicar salida por lote: %v", err)
	}
}

func TestPilotDiagnosticsYChecklistSinSecretos(t *testing.T) {
	svc := pilotService()
	diag, err := svc.Diagnostics(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	text := diag.Text()
	if strings.Contains(text, "SECRETO") || !strings.Contains(strings.ToLower(text), "sin contraseñas") {
		t.Fatalf("diagnóstico inseguro:\n%s", text)
	}
	if diag.Conteos["cfdi_cancelados"] != 1 || diag.UsuariosPorRol["admin"] != 1 {
		t.Fatalf("conteos: %+v roles %v", diag.Conteos, diag.UsuariosPorRol)
	}
	items, err := svc.Checklist(context.Background(), "t1")
	if err != nil || len(items) < 8 {
		t.Fatalf("checklist: %v %v", items, err)
	}
	found := map[string]bool{}
	for _, it := range items {
		found[it.ID] = true
		if it.Estado != "listo" && it.Estado != "pendiente" && it.Estado != "revisar" {
			t.Fatalf("estado inválido: %+v", it)
		}
	}
	for _, id := range []string{"empresa", "fuentes", "respaldo", "salida", "soporte"} {
		if !found[id] {
			t.Fatalf("checklist sin %s", id)
		}
	}
}
