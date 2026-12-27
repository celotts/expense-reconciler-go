package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"expense-reconciler-go/configs"
	httpx "expense-reconciler-go/internal/infrastructure/http"
	"expense-reconciler-go/internal/infrastructure/postgres"
)

type client struct {
	t    *testing.T
	base string
}

func (c client) do(method, path, token string, body any) (int, map[string]any, []byte) {
	c.t.Helper()
	var reader io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		reader = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return resp.StatusCode, m, raw
}
func (c client) upload(path, token, batchID, field, fileName string, data []byte) (int, map[string]any, []byte) {
	c.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("batch_id", batchID)
	fw, _ := mw.CreateFormFile(field, fileName)
	_, _ = fw.Write(data)
	_ = mw.Close()
	req, _ := http.NewRequest("POST", c.base+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return resp.StatusCode, m, raw
}

func (c client) doCookies(method, path, token string, cookies []*http.Cookie, csrf string) (int, map[string]any, []*http.Cookie) {
	c.t.Helper()
	req, _ := http.NewRequest(method, c.base+path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return resp.StatusCode, m, resp.Cookies()
}
func cookieValue(cookies []*http.Cookie, name string) string {
	for _, c := range cookies {
		if c.Name == name {
			return c.Value
		}
	}
	return ""
}
func str(m map[string]any, k string) string  { s, _ := m[k].(string); return s }
func num(m map[string]any, k string) float64 { n, _ := m[k].(float64); return n }

const cfdiXML = `<?xml version="1.0"?><cfdi:Comprobante xmlns:cfdi="http://www.sat.gob.mx/cfd/4" xmlns:tfd="http://www.sat.gob.mx/TimbreFiscalDigital" Version="4.0" Serie="A" Folio="123" FormaPago="03" MetodoPago="PUE" Fecha="2026-01-15T10:00:00" SubTotal="1000.00" Moneda="MXN" Total="1160.00"><cfdi:Emisor Rfc="ABC010101AA1" Nombre="Proveedor SA" RegimenFiscal="601"/><cfdi:Receptor Rfc="AAA010101AA1" UsoCFDI="G03"/><cfdi:Conceptos><cfdi:Concepto Descripcion="Consultoría"/></cfdi:Conceptos><cfdi:Impuestos TotalImpuestosTrasladados="160.00"/><cfdi:Complemento><tfd:TimbreFiscalDigital UUID="aaaaaaaa-1111-2222-3333-444444444444"/></cfdi:Complemento></cfdi:Comprobante>`

func TestIntegration(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL no definido")
	}
	ctx := context.Background()
	pool, err := postgres.NewPool(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	cfg := configs.Config{
		Port: "0", DatabaseURL: dbURL, JWTSecret: "test-secret-0123456789",
		FileStorageDir: t.TempDir(), AccessTTL: time.Hour, RefreshTTL: 24 * time.Hour,
		// La integración registra empresas A/B por la ruta pública: en
		// producción va cerrada, aquí se abre explícito solo para la prueba.
		AppEnv: "test", AllowPublicRegister: true,
	}
	app := httpx.NewApp(cfg, pool)
	if err := app.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `TRUNCATE audit_logs, matches, bank_transactions, documents, batches, funding_sources, sessions, users, tenants CASCADE`); err != nil {
		t.Fatal(err)
	}
	// seed idempotente
	if err := app.SeedDemo(ctx); err != nil {
		t.Fatal(err)
	}
	if err := app.SeedDemo(ctx); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app.Handler)
	defer srv.Close()
	c := client{t: t, base: srv.URL}

	code, demo, _ := c.do("POST", "/api/auth/login", "", map[string]any{"email": "admin@demo.local", "password": "Admin123!", "device": "test"})
	if code != 200 {
		t.Fatalf("login demo %d %v", code, demo)
	}
	code, _, raw := c.do("GET", "/api/users", str(demo, "access_token"), nil)
	var demoUsers []any
	_ = json.Unmarshal(raw, &demoUsers)
	if code != 200 || len(demoUsers) != 5 {
		t.Fatalf("seed usuarios %d %d", code, len(demoUsers))
	}
	code, dash, _ := c.do("GET", "/api/dashboard", str(demo, "access_token"), nil)
	if code != 200 || num(dash, "duplicados") != 1 || num(dash, "requiere_revision") != 1 || num(dash, "conciliados") != 2 {
		t.Fatalf("dashboard demo %d %v", code, dash)
	}

	// registro empresa A y B
	register := func(rfc, email string) map[string]any {
		code, m, _ := c.do("POST", "/api/auth/register", "", map[string]any{
			"company_name": "Empresa " + rfc, "rfc": rfc, "name": "Admin " + rfc, "email": email, "password": "Password123!",
		})
		if code != 201 {
			t.Fatalf("register %s %d %v", rfc, code, m)
		}
		return m
	}
	a := register("AAA010101AA1", "admin@a.local")
	b := register("BBB010101BB1", "admin@b.local")
	adminA, adminB := str(a, "access_token"), str(b, "access_token")

	// RFC inválido
	if code, _, _ := c.do("POST", "/api/auth/register", "", map[string]any{"company_name": "X", "rfc": "mal", "name": "X", "email": "x@x.local", "password": "Password123!"}); code != 422 {
		t.Fatalf("rfc inválido code %d", code)
	}
	// usuarios contador/operador + RBAC
	mkUser := func(email, role string) string {
		code, _, _ := c.do("POST", "/api/users", adminA, map[string]any{"name": role, "email": email, "password": "Password123!", "role": role})
		if code != 201 {
			t.Fatalf("crear usuario %s %d", role, code)
		}
		code, m, _ := c.do("POST", "/api/auth/login", "", map[string]any{"email": email, "password": "Password123!", "device": "test"})
		if code != 200 {
			t.Fatalf("login %s %d", role, code)
		}
		return str(m, "access_token")
	}
	contador := mkUser("contador@a.local", "contador")
	operador := mkUser("digitalizador@a.local", "digitalizador")

	// Mi perfil: cada quien edita su nombre; rol/correo no viajan.
	if code, m, _ := c.do("PUT", "/api/me", operador, map[string]any{"name": "Digitalizador Editado"}); code != 200 || str(m["user"].(map[string]any), "name") != "Digitalizador Editado" {
		t.Fatalf("mi perfil %d %v", code, m)
	}
	if code, _, _ := c.do("PUT", "/api/me", operador, map[string]any{"name": "X", "role": "admin"}); code != 400 {
		t.Fatalf("mi perfil con rol debe ser 400, fue %d", code)
	}
	// Admin edita/desactiva/reactiva sin borrar historial.
	lectura := mkUser("lectura@a.local", "lectura")
	code, _, raw = c.do("GET", "/api/users", adminA, nil)
	var usersA []map[string]any
	_ = json.Unmarshal(raw, &usersA)
	var lecturaID string
	for _, u := range usersA {
		if str(u, "email") == "lectura@a.local" {
			lecturaID = str(u, "id")
		}
	}
	if code != 200 || lecturaID == "" {
		t.Fatalf("listar usuarios A %d", code)
	}
	if code, _, _ := c.do("PUT", "/api/users/"+lecturaID, operador, map[string]any{"active": false}); code != 403 {
		t.Fatalf("digitalizador desactivando debe ser 403, fue %d", code)
	}
	if code, m, _ := c.do("PUT", "/api/users/"+lecturaID, adminA, map[string]any{"name": "Lectura Editada", "role": "aprobador"}); code != 200 || str(m, "role") != "aprobador" {
		t.Fatalf("admin edita usuario %d %v", code, m)
	}
	if code, _, _ := c.do("GET", "/api/me", lectura, nil); code != 401 {
		t.Fatalf("cambio de rol revoca sesiones, fue %d", code)
	}
	code, m, _ := c.do("POST", "/api/auth/login", "", map[string]any{"email": "lectura@a.local", "password": "Password123!", "device": "test"})
	if code != 200 {
		t.Fatalf("login tras cambio de rol %d %v", code, m)
	}
	lectura = str(m, "access_token")
	if code, m, _ := c.do("PUT", "/api/users/"+lecturaID, adminA, map[string]any{"active": false}); code != 200 || m["active"] != false {
		t.Fatalf("desactivar %d %v", code, m)
	}
	if code, _, _ := c.do("GET", "/api/me", lectura, nil); code != 401 {
		t.Fatalf("desactivado con sesión revocada debe ser 401, fue %d", code)
	}
	if code, _, _ := c.do("POST", "/api/auth/login", "", map[string]any{"email": "lectura@a.local", "password": "Password123!", "device": "test"}); code != 401 {
		t.Fatalf("desactivado no entra, fue %d", code)
	}
	if code, m, _ := c.do("PUT", "/api/users/"+lecturaID, adminA, map[string]any{"active": true}); code != 200 || m["active"] != true {
		t.Fatalf("reactivar %d %v", code, m)
	}
	if code, _, _ := c.do("POST", "/api/auth/login", "", map[string]any{"email": "lectura@a.local", "password": "Password123!", "device": "test"}); code != 200 {
		t.Fatalf("reactivado entra de nuevo, fue %d", code)
	}

	code, funding, _ := c.do("POST", "/api/funding-sources", adminA, map[string]any{"name": "Banco A", "type": "banco", "bank": "BBVA", "last4": "9999", "currency": "MXN", "opening_balance_cents": 1000000, "active": true})
	if code != 201 {
		t.Fatalf("funding %d %v", code, funding)
	}
	fundingID := str(funding, "id")
	if code, _, _ := c.do("POST", "/api/funding-sources", operador, map[string]any{"name": "X", "type": "banco"}); code != 403 {
		t.Fatalf("operador funding debe ser 403, fue %d", code)
	}
	if code, _, _ := c.do("POST", "/api/batches", operador, map[string]any{"funding_source_id": fundingID, "period_year": 2026, "period_month": 1}); code != 403 {
		t.Fatalf("operador lote debe ser 403, fue %d", code)
	}
	code, batch, _ := c.do("POST", "/api/batches", contador, map[string]any{"funding_source_id": fundingID, "period_year": 2026, "period_month": 1, "expected_total_cents": 0})
	if code != 201 || !strings.HasPrefix(str(batch, "folio"), "LOT-2026-01-") {
		t.Fatalf("batch %d %v", code, batch)
	}
	batchID := str(batch, "id")

	// aislamiento: B no ve el lote ni puede operar sobre él
	if code, _, _ := c.do("GET", "/api/batches/"+batchID, adminB, nil); code != 404 {
		t.Fatalf("aislamiento lote %d", code)
	}

	// puerta aritmética
	code, gateDoc, _ := c.do("POST", "/api/documents/manual", operador, map[string]any{
		"batch_id": batchID, "kind": "ticket", "issuer_rfc": "XYZ020202BB2", "issuer_name": "Tienda",
		"folio": "G1", "issued_at": "2026-01-10", "subtotal_cents": 10000, "tax_cents": 1600, "total_cents": 15000,
	})
	if code != 201 || str(gateDoc, "status") != "requiere_revision" || !strings.Contains(str(gateDoc, "review_reason"), "no cuadra") {
		t.Fatalf("gate %d %v", code, gateDoc)
	}
	// corregir el documento lo valida
	code, fixed, _ := c.do("PUT", "/api/documents/"+str(gateDoc, "id"), operador, map[string]any{
		"kind": "ticket", "issuer_rfc": "XYZ020202BB2", "issuer_name": "Tienda", "folio": "G1",
		"issued_at": "2026-01-10", "subtotal_cents": 10000, "tax_cents": 1600, "total_cents": 11600,
		"reason": "El total impreso es 116.00; la aritmética no cuadraba",
	})
	if code != 200 || str(fixed, "status") != "validado" {
		t.Fatalf("corregir %d %v", code, fixed)
	}

	// CFDI real + duplicado hash 409 + original byte por byte
	code, up, _ := c.upload("/api/documents/upload", operador, batchID, "files", "factura.xml", []byte(cfdiXML))
	docs, _ := up["documents"].([]any)
	if code != 201 || len(docs) != 1 {
		t.Fatalf("upload cfdi %d %v", code, up)
	}
	cfdiDoc := docs[0].(map[string]any)
	// El fixture NO trae Sello/Certificado/NoCertificado ni sellos del
	// timbre: debe quedar en revisión, nunca validado (no se debilita la
	// verificación del sello para que pase el fixture).
	if str(cfdiDoc, "status") != "requiere_revision" || num(cfdiDoc, "total_cents") != 116000 || str(cfdiDoc, "uuid") == "" {
		t.Fatalf("cfdi sin sello debe requerir revisión: %v", cfdiDoc)
	}
	// Duplicado por hash: 207 con resumen por archivo (duplicado, no error genérico)
	if code, dupUp, _ := c.upload("/api/documents/upload", operador, batchID, "files", "factura.xml", []byte(cfdiXML)); code != 207 || len(dupUp["errors"].([]any)) != 1 {
		t.Fatalf("duplicado hash debe ser 207 con 1 error en resumen, fue %d %v", code, dupUp)
	}
	// Fase 1: CFDI sin sello y sin verificar ante el SAT: no deducible,
	// IVA no acreditable, estado sin_verificar.
	if cfdiDoc["deductible"] != false || num(cfdiDoc, "creditable_iva_cents") != 0 || str(cfdiDoc, "cfdi_status") != "sin_verificar" {
		t.Fatalf("fase1 cfdi %v", cfdiDoc)
	}
	// Fase 1: gasto arriba del límite queda pendiente; solo el administrador lo aprueba
	code, bigDoc, _ := c.do("POST", "/api/documents/manual", operador, map[string]any{
		"batch_id": batchID, "kind": "ticket", "issuer_name": "Equipo", "folio": "BIG1", "issued_at": "2026-01-20",
		"subtotal_cents": 600000, "tax_cents": 0, "total_cents": 600000, "responsible_name": "Operador",
		"accounting_account": "603-01", "cost_center": "Operaciones",
	})
	if code != 201 || str(bigDoc, "approval_status") != "pendiente" || bigDoc["deductible"] != false {
		t.Fatalf("fase1 aprobación pendiente %d %v", code, bigDoc)
	}
	if code, _, _ := c.do("POST", "/api/documents/"+str(bigDoc, "id")+"/approval", operador, map[string]any{"decision": "aprobado", "reason": "x"}); code != 403 {
		t.Fatalf("operador aprobar debe ser 403, fue %d", code)
	}
	// Bandeja solo administrador: contador recibe 403 y el intento se audita.
	if code, _, raw := c.do("GET", "/api/approvals/pending?page=1&page_size=10", contador, nil); code != 403 || !strings.Contains(string(raw), "permiso") {
		t.Fatalf("contador en bandeja debe ser 403 en español, fue %d %s", code, raw)
	}
	if code, _, raw := c.do("GET", "/api/approvals/pending?page=1&page_size=10&category=gasto_pendiente", adminA, nil); code != 200 || !strings.Contains(string(raw), str(bigDoc, "id")) {
		t.Fatalf("bandeja admin debe traer el gasto pendiente, fue %d %s", code, raw)
	}
	if code, _, _ := c.do("POST", "/api/documents/"+str(bigDoc, "id")+"/approval", contador, map[string]any{"decision": "aprobado", "reason": "Revisado"}); code != 403 {
		t.Fatalf("contador aprobar debe ser 403, fue %d", code)
	}
	code, approved, _ := c.do("POST", "/api/documents/"+str(bigDoc, "id")+"/approval", adminA, map[string]any{"decision": "aprobado", "reason": "Revisado"})
	if code != 200 || str(approved, "approval_status") != "aprobado" || str(approved, "approver_name") == "" {
		t.Fatalf("fase1 aprobación %d %v", code, approved)
	}
	// Fase 1: conciliación bancaria formal responde y cuadra saldos
	code, br, _ := c.do("GET", "/api/batches/"+batchID+"/bank-reconciliation", contador, nil)
	if code != 200 || num(br, "opening_balance_cents") != 1000000 || str(br, "explanation") == "" {
		t.Fatalf("fase1 bank-rec %d %v", code, br)
	}
	// duplicado por contenido (manual con mismo emisor/uuid/total/fecha)
	code, dupDoc, _ := c.do("POST", "/api/documents/manual", operador, map[string]any{
		"batch_id": batchID, "kind": "manual", "issuer_rfc": "ABC010101AA1", "folio": "A123",
		"uuid": "aaaaaaaa-1111-2222-3333-444444444444", "issued_at": "2026-01-15",
		"subtotal_cents": 100000, "tax_cents": 16000, "total_cents": 116000,
	})
	if code != 201 || str(dupDoc, "status") != "duplicado" || dupDoc["duplicate_of"] == nil {
		t.Fatalf("duplicado contenido %d %v", code, dupDoc)
	}
	// imagen: mock honesto -> requiere_revision, original intacto
	img := []byte{0xFF, 0xD8, 0xFF, 0x00, 0x01, 0x02}
	code, upImg, _ := c.upload("/api/documents/upload", operador, batchID, "files", "ticket.jpg", img)
	imgDocs, _ := upImg["documents"].([]any)
	if code != 201 || len(imgDocs) != 1 || str(imgDocs[0].(map[string]any), "status") != "requiere_revision" {
		t.Fatalf("imagen %d %v", code, upImg)
	}
	imgID := str(imgDocs[0].(map[string]any), "id")
	code, _, raw = c.do("GET", "/api/documents/"+imgID+"/original", operador, nil)
	if code != 200 || !bytes.Equal(raw, img) {
		t.Fatalf("original %d %v", code, raw)
	}
	if code, _, _ := c.do("GET", "/api/documents/"+imgID+"/original", adminB, nil); code != 404 {
		t.Fatalf("original aislamiento %d", code)
	}
	// volver a leer sin re-subir: imagen sin IA queda como estaba; CFDI se relee
	code, rep, _ := c.do("POST", "/api/documents/"+imgID+"/reprocess", operador, map[string]any{})
	repDoc, _ := rep["document"].(map[string]any)
	if code != 200 || rep["updated"] != false || str(repDoc, "status") != "requiere_revision" || str(rep, "message") == "" {
		t.Fatalf("reprocess imagen %d %v", code, rep)
	}
	code, rep, _ = c.do("POST", "/api/documents/"+str(cfdiDoc, "id")+"/reprocess", operador, map[string]any{})
	repDoc, _ = rep["document"].(map[string]any)
	if code != 200 || rep["updated"] != true || num(repDoc, "total_cents") != 116000 {
		t.Fatalf("reprocess cfdi %d %v", code, rep)
	}
	if code, _, _ := c.do("POST", "/api/documents/"+imgID+"/reprocess", adminB, map[string]any{}); code != 404 {
		t.Fatalf("reprocess aislamiento %d", code)
	}

	// CSV banco + duplicados al reimportar
	csvData := "Fecha,Descripción,Referencia,Cargo,Abono,Saldo\n16/01/2026,PAGO PROVEEDOR A123,REF1,\"1,160.00\",,\"8,840.00\"\n2026-01-11,CARGO TIENDA,REF2,116.00,,\n"
	code, imp, _ := c.upload("/api/transactions/import", contador, batchID, "file", "banco.csv", []byte(csvData))
	if code != 200 || num(imp, "imported") != 2 {
		t.Fatalf("import csv %d %v", code, imp)
	}
	code, imp2, _ := c.upload("/api/transactions/import", contador, batchID, "file", "banco.csv", []byte(csvData))
	if code != 200 || num(imp2, "imported") != 0 || num(imp2, "duplicates") != 2 {
		t.Fatalf("import csv dup %d %v", code, imp2)
	}

	// sugerencias + auto
	code, _, raw = c.do("GET", "/api/matches/suggestions?batch_id="+batchID, contador, nil)
	var suggestions []any
	_ = json.Unmarshal(raw, &suggestions)
	if code != 200 || len(suggestions) == 0 {
		t.Fatalf("sugerencias %d %s", code, raw)
	}
	code, auto, _ := c.do("POST", "/api/matches/auto", contador, map[string]any{"batch_id": batchID, "tolerance_cents": 0, "tolerance_days": 7})
	// Solo concilia el ticket corregido ($116): el CFDI sin sello sigue en
	// revisión y no se concilia hasta corregirlo/verificarlo.
	if code != 200 || num(auto, "matched") != 1 {
		t.Fatalf("auto %d %v", code, auto)
	}
	// operador no concilia
	if code, _, _ := c.do("POST", "/api/matches/auto", operador, map[string]any{"batch_id": batchID}); code != 403 {
		t.Fatalf("operador auto 403, fue %d", code)
	}

	// grupo: 2 docs -> 1 movimiento, luego deshacer uno
	mkDoc := func(folio string, total int64) string {
		code, m, _ := c.do("POST", "/api/documents/manual", operador, map[string]any{
			"batch_id": batchID, "kind": "manual", "issuer_rfc": "XYZ020202BB2", "folio": folio,
			"issued_at": "2026-01-20", "total_cents": total,
		})
		if code != 201 {
			t.Fatalf("doc grupo %d %v", code, m)
		}
		return str(m, "id")
	}
	mkTxn := func(desc string, amount int64) string {
		code, m, _ := c.do("POST", "/api/transactions", contador, map[string]any{
			"batch_id": batchID, "txn_date": "2026-01-21", "description": desc, "amount_cents": amount,
		})
		if code != 201 {
			t.Fatalf("txn %d %v", code, m)
		}
		return str(m, "id")
	}
	g1, g2 := mkDoc("GR1", 3000), mkDoc("GR2", 2000)
	gtxn := mkTxn("CARGO GRUPO", -5000)
	code, _, raw = c.do("POST", "/api/matches", contador, map[string]any{"document_ids": []string{g1, g2}, "bank_transaction_id": gtxn})
	var groupMatches []map[string]any
	_ = json.Unmarshal(raw, &groupMatches)
	if code != 201 || len(groupMatches) != 2 {
		t.Fatalf("grupo %d %s", code, raw)
	}
	code, txnAfter, _ := c.do("GET", "/api/transactions?batch_id="+batchID+"&status=conciliado", contador, nil)
	_ = txnAfter
	if code != 200 {
		t.Fatalf("txns conciliadas %d", code)
	}
	undoID := ""
	for _, m := range groupMatches {
		if str(m, "document_id") == g1 {
			undoID = str(m, "id")
		}
	}
	if code, _, _ := c.do("DELETE", "/api/matches/"+undoID, contador, nil); code != 200 {
		t.Fatalf("deshacer %d", code)
	}
	code, docAfter, _ := c.do("GET", "/api/documents/"+g1, contador, nil)
	if code != 200 || str(docAfter, "status") != "validado" {
		t.Fatalf("doc tras deshacer %v", docAfter)
	}
	// suma que supera el cargo -> 422 (quedan 2000 conciliados; 2000+3001 > 5000)
	tooBig := mkDoc("GR3", 3001)
	if code, _, _ := c.do("POST", "/api/matches", contador, map[string]any{"document_ids": []string{tooBig}, "bank_transaction_id": gtxn}); code != 422 {
		t.Fatalf("suma supera cargo debe ser 422, fue %d", code)
	}

	// concurrencia: mismo documento contra dos movimientos a la vez
	raceDoc := mkDoc("RACE1", 10000)
	raceTxn1 := mkTxn("CARGO CARRERA 1", -10000)
	raceTxn2 := mkTxn("CARGO CARRERA 2", -10000)
	codes := make([]int, 2)
	var wg sync.WaitGroup
	for i, txnID := range []string{raceTxn1, raceTxn2} {
		wg.Add(1)
		go func(i int, txnID string) {
			defer wg.Done()
			code, _, _ := c.do("POST", "/api/matches", contador, map[string]any{"document_ids": []string{raceDoc}, "bank_transaction_id": txnID})
			codes[i] = code
		}(i, txnID)
	}
	wg.Wait()
	success := 0
	for _, code := range codes {
		if code == 201 {
			success++
		}
	}
	if success != 1 {
		t.Fatalf("doble conciliación concurrente: códigos %v", codes)
	}

	// cierre con diferencia: bloqueado, override sin motivo bloqueado, con motivo ok
	code, batch2, _ := c.do("POST", "/api/batches", contador, map[string]any{"funding_source_id": fundingID, "period_year": 2026, "period_month": 2})
	if code != 201 {
		t.Fatalf("batch2 %d", code)
	}
	batch2ID := str(batch2, "id")
	c.do("POST", "/api/documents/manual", operador, map[string]any{"batch_id": batch2ID, "kind": "manual", "folio": "X1", "issued_at": "2026-02-01", "total_cents": 5000})
	if code, m, _ := c.do("POST", "/api/batches/"+batch2ID+"/close", contador, map[string]any{}); code != 422 {
		t.Fatalf("cierre con diferencia %d %v", code, m)
	}
	if code, _, _ := c.do("POST", "/api/batches/"+batch2ID+"/close", contador, map[string]any{"override": true}); code != 422 {
		t.Fatalf("override sin motivo %d", code)
	}
	code, closed, _ := c.do("POST", "/api/batches/"+batch2ID+"/close", contador, map[string]any{"override": true, "reason": "Diferencia aprobada por dirección"})
	if code != 200 || str(closed, "status") != "cerrado" {
		t.Fatalf("cierre override %d %v", code, closed)
	}
	code, comp, _ := c.do("POST", "/api/batches/"+batch2ID+"/complementary", contador, nil)
	if code != 201 || comp["is_complementary"] != true || str(comp, "parent_batch_id") != batch2ID {
		t.Fatalf("complementario %d %v", code, comp)
	}
	code, reopened, _ := c.do("POST", "/api/batches/"+batch2ID+"/reopen", contador, map[string]any{"reason": "Llegó un comprobante extemporáneo"})
	if code != 200 || str(reopened, "status") != "abierto" {
		t.Fatalf("reabrir %d %v", code, reopened)
	}

	// export csv + xlsx
	code, _, raw = c.do("GET", "/api/export?batch_id="+batchID+"&format=csv&type=reconciliation", contador, nil)
	if code != 200 || !strings.Contains(string(raw), "Comprobante") {
		t.Fatalf("export csv %d", code)
	}
	code, _, raw = c.do("GET", "/api/export?batch_id="+batchID+"&format=xlsx&type=pending", contador, nil)
	if code != 200 || len(raw) < 2 || raw[0] != 'P' || raw[1] != 'K' {
		t.Fatalf("export xlsx %d", code)
	}
	if code, _, _ := c.do("GET", "/api/export?format=csv", operador, nil); code != 403 {
		t.Fatalf("operador export 403, fue %d", code)
	}

	// auditoría legible
	code, _, raw = c.do("GET", "/api/audit", contador, nil)
	if code != 200 || !strings.Contains(string(raw), "lote") {
		t.Fatalf("audit %d %s", code, raw[:min(200, len(raw))])
	}

	// refresh rotativo por cookie HttpOnly + CSRF; nunca en JSON.
	loginBody, _ := json.Marshal(map[string]any{"email": "contador@a.local", "password": "Password123!", "device": "celular"})
	loginReq, _ := http.NewRequest("POST", c.base+"/api/auth/login", bytes.NewReader(loginBody))
	loginReq.Header.Set("Content-Type", "application/json")
	loginResp, err := http.DefaultClient.Do(loginReq)
	if err != nil {
		t.Fatal(err)
	}
	loginRaw, _ := io.ReadAll(loginResp.Body)
	loginResp.Body.Close()
	var login map[string]any
	_ = json.Unmarshal(loginRaw, &login)
	code = loginResp.StatusCode
	if code != 200 || str(login, "refresh_token") != "" {
		t.Fatalf("login refresh %d %v", code, login)
	}
	loginCookies := loginResp.Cookies()
	var refreshCookie *http.Cookie
	for _, cookie := range loginCookies {
		if cookie.Name == "gr_refresh" {
			refreshCookie = cookie
		}
	}
	if refreshCookie == nil || !refreshCookie.HttpOnly || !refreshCookie.Secure || refreshCookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie refresh insegura: %+v", refreshCookie)
	}
	if code, _, _ := c.doCookies("POST", "/api/auth/refresh", "", loginCookies, ""); code != 403 {
		t.Fatalf("refresh sin CSRF debe ser 403, fue %d", code)
	}
	code, refreshed, refreshedCookies := c.doCookies("POST", "/api/auth/refresh", "", loginCookies, cookieValue(loginCookies, "gr_csrf"))
	if code != 200 || str(refreshed, "refresh_token") != "" || cookieValue(refreshedCookies, "gr_refresh") == refreshCookie.Value {
		t.Fatalf("refresh %d %v", code, refreshed)
	}
	if code, _, _ := c.doCookies("POST", "/api/auth/refresh", "", loginCookies, cookieValue(loginCookies, "gr_csrf")); code != 401 {
		t.Fatalf("refresh viejo debe fallar, fue %d", code)
	}
	newAccess := str(refreshed, "access_token")
	code, _, raw = c.do("GET", "/api/auth/sessions", newAccess, nil)
	if code != 200 || !strings.Contains(string(raw), "celular") {
		t.Fatalf("sesiones %d %s", code, raw)
	}
	if code, _, _ := c.doCookies("POST", "/api/auth/logout", newAccess, refreshedCookies, cookieValue(refreshedCookies, "gr_csrf")); code != 200 {
		t.Fatalf("logout %d", code)
	}
	if code, _, _ := c.do("GET", "/api/me", newAccess, nil); code != 401 {
		t.Fatalf("access revocado debe ser 401, fue %d", code)
	}
	// Endurecimiento: SAT apagado deja sin_verificar sin romper la base,
	// un HTML renombrado a .jpg no entra y la demo se desactiva al apagarla.
	if code, sat, _ := c.do("POST", "/api/documents/"+str(cfdiDoc, "id")+"/verify-sat", contador, map[string]any{}); code != 200 || str(sat, "cfdi_status") != "sin_verificar" {
		t.Fatalf("verify-sat apagado %d %v", code, sat)
	}
	if code, up, _ := c.upload("/api/documents/upload", operador, batchID, "files", "ticket.jpg", []byte("<html>no soy foto</html>")); code != 207 || len(up["errors"].([]any)) != 1 {
		t.Fatalf("magic bytes debe rechazar con resumen 207, fue %d %v", code, up)
	}
	if n, err := app.DisableDemo(ctx); err != nil || n != 5 {
		t.Fatalf("DisableDemo n=%d err=%v", n, err)
	}
	if code, _, _ := c.do("POST", "/api/auth/login", "", map[string]any{"email": "admin@demo.local", "password": "Admin123!"}); code != 401 {
		t.Fatalf("demo desactivada debe dar 401, fue %d", code)
	}
	fmt.Println("integración OK")
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
