package handlers_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	apprec "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/infrastructure/http/dto"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
	"expense-reconciler-go/internal/infrastructure/security"

	handlers "expense-reconciler-go/internal/infrastructure/http/handlers"
)

var qaJWT = security.JWTManager{Secret: []byte("secreto-solo-para-pruebas-qa"), TTL: time.Hour}

func qaToken(t *testing.T, role string) string {
	t.Helper()
	tok, err := qaJWT.Issue(security.Claims{
		Subject: "u1", TenantID: "t1", Role: role, Name: "Ana Contadora", JTI: "jti-qa",
	})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// qaExpiredToken firma un JWT ya vencido a mano: Issue rechaza TTL<=0
// a propósito (nadie emite tokens muertos en producción), así que el
// vencido de prueba se construye con la misma firma HS256.
func qaExpiredToken(t *testing.T) string {
	t.Helper()
	now := time.Now()
	claims := security.Claims{
		Subject: "u1", TenantID: "t1", Role: "contador", JTI: "jti-vencido",
		Iat: now.Add(-2 * time.Hour).Unix(), Exp: now.Add(-time.Hour).Unix(),
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	unsigned := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`)) +
		"." + base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, qaJWT.Secret)
	mac.Write([]byte(unsigned))
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func qaChain(roles []string, audit func(ctx context.Context, tenantID, actorID, actorName, action, summary string), next http.HandlerFunc) http.Handler {
	return middleware.Authenticator{JWT: qaJWT}.Handler(
		middleware.RequireRoleAudited(roles, audit)(next))
}

// Sin token, token vencido, mal formado o alterado: 401 en español, sin 500
// y sin llegar al handler. El esquema bearer en minúsculas sí es válido.
func TestQASinTokenYTokenInvalido401(t *testing.T) {
	vencido := qaExpiredToken(t)
	valido := qaToken(t, "contador")
	partes := strings.Split(valido, ".")
	alterado := partes[0] + "." + "A" + partes[1][1:] + "." + partes[2]
	if alterado == valido {
		alterado = partes[0] + "." + "B" + partes[1][1:] + "." + partes[2]
	}
	casos := map[string]string{
		"sin header":      "",
		"solo Bearer":     "Bearer",
		"no es JWT":       "Bearer no-es-un-jwt",
		"otro esquema":    "Token " + valido,
		"vencido":         "Bearer " + vencido,
		"alterado":        "Bearer " + alterado,
		"con espacios":    "Bearer " + valido + " extra",
		"tenant en query": "",
	}
	for nombre, header := range casos {
		llamado := false
		h := qaChain([]string{"contador"}, nil, func(w http.ResponseWriter, r *http.Request) {
			llamado = true
			handlers.WriteJSON(w, http.StatusOK, map[string]string{"ok": "si"})
		})
		req := httptest.NewRequest(http.MethodGet, "/api/documents?tenant_id=otra-empresa", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		req.Header.Set("X-Tenant-ID", "otra-empresa")
		recorder := httptest.NewRecorder()
		h.ServeHTTP(recorder, req)
		if recorder.Code != http.StatusUnauthorized || llamado {
			t.Fatalf("%s: código %d llamado=%v cuerpo %s", nombre, recorder.Code, llamado, recorder.Body.String())
		}
		if !strings.Contains(recorder.Body.String(), "sesión") {
			t.Fatalf("%s: el 401 debe venir en español: %s", nombre, recorder.Body.String())
		}
		if recorder.Header().Get("WWW-Authenticate") != "Bearer" {
			t.Fatalf("%s: falta WWW-Authenticate", nombre)
		}
	}
	// bearer en minúsculas con token válido pasa.
	h := qaChain([]string{"contador"}, nil, func(w http.ResponseWriter, r *http.Request) {
		handlers.WriteJSON(w, http.StatusOK, map[string]string{"ok": "si"})
	})
	req := httptest.NewRequest(http.MethodGet, "/api/documents", nil)
	req.Header.Set("Authorization", "bearer "+valido)
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("bearer minúsculas: código %d cuerpo %s", recorder.Code, recorder.Body.String())
	}
}

// Rol sin permiso: 403 en español y queda auditado en la empresa del actor.
// Sin claims (ruta mal armada) es 401, no 403.
func TestQARolSinPermiso403Auditado(t *testing.T) {
	var auditTenant, auditAction, auditSummary string
	audit := func(_ context.Context, tenantID, _, _, action, summary string) {
		auditTenant, auditAction, auditSummary = tenantID, action, summary
	}
	h := qaChain([]string{"admin", "contador"}, audit, func(w http.ResponseWriter, r *http.Request) {
		handlers.WriteJSON(w, http.StatusOK, map[string]string{"ok": "si"})
	})
	req := httptest.NewRequest(http.MethodPost, "/api/batches", nil)
	req.Header.Set("Authorization", "Bearer "+qaToken(t, "lectura"))
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("lectura creando lote: código %d cuerpo %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "tu rol no tiene permiso") {
		t.Fatalf("403 debe venir en español: %s", recorder.Body.String())
	}
	if auditTenant != "t1" || auditAction != "acceso_denegado" || !strings.Contains(auditSummary, "lectura") {
		t.Fatalf("el 403 debe auditarse en t1: tenant=%q action=%q summary=%q", auditTenant, auditAction, auditSummary)
	}

	sinClaims := middleware.RequireRole("admin")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.WriteJSON(w, http.StatusOK, map[string]string{"ok": "si"})
	}))
	recorder = httptest.NewRecorder()
	sinClaims.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/users", nil))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("sin claims debe ser 401, no %d", recorder.Code)
	}
}

// tenant/company manipulados en query y headers se ignoran: manda el JWT.
// El original de otra empresa es 404 genérico, sin filtrar datos, y el
// intento queda auditado en la empresa del actor.
func TestQATenantManipuladoYOriginalAjeno404(t *testing.T) {
	repo := newFakeFindingsRepo()
	repo.docs["doc-ajeno"] = rec.Document{
		ID: "doc-ajeno", TenantID: "otra-empresa", BatchID: "lote-nov",
		Kind: "ticket", Status: "validado", TotalCents: 99900, StoragePath: "x/ticket.pdf", FileName: "ticket.pdf",
	}
	var auditTenant, auditAction string
	h := handlers.DocumentHandler{
		Service: apprec.IngestionService{Repo: repo},
		Audit: func(_ context.Context, tenantID, _, _, action, _ string) {
			auditTenant, auditAction = tenantID, action
		},
	}
	chain := qaChain([]string{"contador"}, nil, h.Original)
	req := httptest.NewRequest(http.MethodGet, "/api/documents/doc-ajeno/original?tenant_id=otra-empresa&company_id=otra-empresa", nil)
	req.Header.Set("Authorization", "Bearer "+qaToken(t, "contador"))
	req.Header.Set("X-Tenant-ID", "otra-empresa")
	req.SetPathValue("id", "doc-ajeno")
	recorder := httptest.NewRecorder()
	chain.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("original ajeno: código %d cuerpo %s", recorder.Code, recorder.Body.String())
	}
	if strings.Contains(recorder.Body.String(), "otra-empresa") || strings.Contains(recorder.Body.String(), "999") {
		t.Fatalf("el 404 no debe filtrar datos de la otra empresa: %s", recorder.Body.String())
	}
	if auditTenant != "t1" || auditAction != "acceso_original_no_encontrado" {
		t.Fatalf("el intento debe auditarse en t1: tenant=%q action=%q", auditTenant, auditAction)
	}
}

func qaDecode(payload, contentType string) (int, string) {
	req := httptest.NewRequest(http.MethodPost, "/api/documents/manual", strings.NewReader(payload))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	recorder := httptest.NewRecorder()
	var doc dto.DocumentRequest
	if handlers.Decode(recorder, req, &doc) {
		return http.StatusOK, ""
	}
	return recorder.Code, recorder.Body.String()
}

// Campos que decide el servidor y tipos incorrectos: 400 claro, nunca 500
// ni aceptación silenciosa.
func TestQACamposPeligrososYTiposIncorrectos(t *testing.T) {
	for _, campo := range []string{"tenant_id", "company_id", "status", "approval_status", "extemporaneous", "requires_approval", "duplicate_of"} {
		code, body := qaDecode(`{"batch_id":"lote-dic","kind":"manual","`+campo+`":"x"}`, "application/json")
		if code != http.StatusBadRequest || !strings.Contains(body, "campo no permitido") || !strings.Contains(body, campo) {
			t.Fatalf("campo %s: código %d cuerpo %s", campo, code, body)
		}
	}
	casos := []struct {
		nombre, payload, ct string
		code                int
		contiene            string
	}{
		{"total como texto", `{"total_cents":"116.00"}`, "application/json", 400, "total_cents"},
		{"total con decimales", `{"total_cents":116.5}`, "application/json", 400, "total_cents"},
		{"json roto", `{"batch_id":`, "application/json", 400, "JSON válido"},
		{"sin cuerpo", ``, "application/json", 400, "falta el cuerpo"},
		{"dos objetos", `{} {}`, "application/json", 400, "un solo objeto"},
		{"arreglo en vez de objeto", `[]`, "application/json", 400, ""},
		{"content-type texto", `{}`, "text/plain", 415, "application/json"},
		{"content-type casi json", `{}`, "application/jsonx", 415, "application/json"},
		{"json con charset", `{"batch_id":"lote-dic"}`, "application/json; charset=utf-8", 200, ""},
	}
	for _, c := range casos {
		code, body := qaDecode(c.payload, c.ct)
		if code != c.code || (c.contiene != "" && !strings.Contains(body, c.contiene)) {
			t.Fatalf("%s: código %d (esperado %d) cuerpo %s", c.nombre, code, c.code, body)
		}
	}
}

// JSON enorme: 413 claro, no 400 genérico ni lectura sin límite.
func TestQAJSONEnorme413(t *testing.T) {
	payload := `{"description":"` + strings.Repeat("a", (1<<20)+100) + `"}`
	code, body := qaDecode(payload, "application/json")
	if code != http.StatusRequestEntityTooLarge || !strings.Contains(body, "1 MB") {
		t.Fatalf("JSON enorme: código %d cuerpo %s", code, body)
	}
}

// Cuerpo opcional chunked (sin Content-Length) también se valida: antes se
// ignoraba entero, incluido un override o un campo peligroso.
func TestQADecodeOptionalChunked(t *testing.T) {
	var req dto.CloseRequest
	reqHTTP := httptest.NewRequest(http.MethodPost, "/api/batches/lote-dic/close", strings.NewReader(`{"override":true,"tenant_id":"otra"}`))
	reqHTTP.Header.Set("Content-Type", "application/json")
	reqHTTP.ContentLength = -1
	recorder := httptest.NewRecorder()
	if handlers.DecodeOptional(recorder, reqHTTP, &req) || recorder.Code != http.StatusBadRequest {
		t.Fatalf("chunked con tenant_id: código %d cuerpo %s", recorder.Code, recorder.Body.String())
	}
	// Sin cuerpo sigue siendo válido.
	reqHTTP = httptest.NewRequest(http.MethodPost, "/api/batches/lote-dic/close", nil)
	recorder = httptest.NewRecorder()
	if !handlers.DecodeOptional(recorder, reqHTTP, &req) {
		t.Fatalf("sin cuerpo debe ser válido: código %d cuerpo %s", recorder.Code, recorder.Body.String())
	}
}

// Ningún error interno filtra SQL/stack; los mensajes redactados para el
// usuario (validación, conflicto, credenciales) sí llegan tal cual.
func TestQAWriteErrorNoFiltraInternos(t *testing.T) {
	casos := []struct {
		nombre   string
		err      error
		code     int
		contiene string
		prohibe  string
	}{
		{"sql envuelto en validación", fmt.Errorf("%w: SELECT * FROM documents WHERE tenant_id=$1 pq: duplicate key", shared.ErrValidation), 422, "revisa los datos", "SELECT"},
		{"error crudo de base", errors.New("pgx: dial tcp 10.0.0.1:5432 connection refused"), 500, "error inesperado", "pgx"},
		{"validación redactada", shared.Validation("el total no cuadra con subtotal más impuestos"), 422, "el total no cuadra", ""},
		{"conflicto redactado", shared.Conflict("ese lote está cerrado"), 409, "ese lote está cerrado", ""},
		{"credenciales redactado", fmt.Errorf("%w: correo o contraseña incorrectos", shared.ErrUnauthorized), 401, "correo o contraseña incorrectos", "no autorizado:"},
		{"no encontrado genérico", shared.ErrNotFound, 404, "no se encontró", ""},
		{"prohibido genérico", shared.ErrForbidden, 403, "tu rol no tiene permiso", ""},
	}
	for _, c := range casos {
		recorder := httptest.NewRecorder()
		handlers.WriteError(recorder, c.err)
		body := recorder.Body.String()
		if recorder.Code != c.code || !strings.Contains(body, c.contiene) || (c.prohibe != "" && strings.Contains(body, c.prohibe)) {
			t.Fatalf("%s: código %d cuerpo %s", c.nombre, recorder.Code, body)
		}
	}
}

// Método no permitido en JSON en español (no el texto plano del mux) y
// panic convertido en 500 genérico sin stack ni mensaje interno.
func TestQAMetodoNoPermitidoYPanic(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/documents", func(w http.ResponseWriter, r *http.Request) {
		handlers.WriteJSON(w, http.StatusOK, map[string]string{"ok": "si"})
	})
	h := middleware.MethodNotAllowedJSON(mux)
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, httptest.NewRequest(http.MethodDelete, "/api/documents", nil))
	if recorder.Code != http.StatusMethodNotAllowed || !strings.Contains(recorder.Body.String(), "método no permitido") {
		t.Fatalf("DELETE en ruta GET: código %d cuerpo %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Header().Get("Allow"), "GET") {
		t.Fatalf("el 405 debe conservar Allow: %q", recorder.Header().Get("Allow"))
	}

	conPanic := middleware.Recovery(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom-detalle-interno")
	}))
	recorder = httptest.NewRecorder()
	conPanic.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/documents", nil))
	if recorder.Code != http.StatusInternalServerError || strings.Contains(recorder.Body.String(), "boom") || strings.Contains(recorder.Body.String(), "goroutine") {
		t.Fatalf("panic: código %d cuerpo %s", recorder.Code, recorder.Body.String())
	}
}

// IDs mal formados: mismo 404 genérico que un recurso ajeno, sin tocar SQL.
func TestQAIDMalFormado404(t *testing.T) {
	h := handlers.DocumentHandler{Service: apprec.IngestionService{Repo: newFakeFindingsRepo()}}
	for _, id := range []string{"../../etc/passwd", "id con espacios", strings.Repeat("a", 65), "id;DROP", "STRESS-no-existe"} {
		req := httptest.NewRequest(http.MethodGet, "/api/documents/x", nil)
		req.SetPathValue("id", id)
		recorder := httptest.NewRecorder()
		h.Get(recorder, req)
		if recorder.Code != http.StatusNotFound {
			t.Fatalf("id %q: código %d cuerpo %s", id, recorder.Code, recorder.Body.String())
		}
	}
	// batch_id mal formado en query: 400 claro.
	recorder := httptest.NewRecorder()
	h.List(recorder, httptest.NewRequest(http.MethodGet, "/api/documents?batch_id=id%20malo", nil))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("batch_id mal formado: código %d cuerpo %s", recorder.Code, recorder.Body.String())
	}
}

// Tolerancias absurdas de auto-conciliación y formato de exportación
// inválido se rechazan antes de tocar el servicio.
func TestQAAutoMatchYExportAcotados(t *testing.T) {
	h := handlers.MatchHandler{}
	for _, payload := range []string{
		`{"batch_id":"lote-dic","tolerance_cents":999999999}`,
		`{"batch_id":"lote-dic","tolerance_days":-1}`,
		`{"batch_id":"lote-dic","tolerance_days":9999}`,
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/matches/auto", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		h.Auto(recorder, req)
		if recorder.Code != http.StatusUnprocessableEntity {
			t.Fatalf("auto %s: código %d cuerpo %s", payload, recorder.Code, recorder.Body.String())
		}
	}
	recorder := httptest.NewRecorder()
	h.ExportFile(recorder, httptest.NewRequest(http.MethodGet, "/api/export?format=pdf", nil))
	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("export pdf: código %d cuerpo %s", recorder.Code, recorder.Body.String())
	}
}

// Subida sin archivos: 422 claro, no un 201 vacío auditado como digitalización.
func TestQAUploadSinArchivos422(t *testing.T) {
	h := findingsHandler(newFakeFindingsRepo())
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("batch_id", "lote-dic")
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/documents/upload", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	recorder := httptest.NewRecorder()
	h.Upload(recorder, req)
	if recorder.Code != http.StatusUnprocessableEntity || !strings.Contains(recorder.Body.String(), "ningún archivo") {
		t.Fatalf("upload vacío: código %d cuerpo %s", recorder.Code, recorder.Body.String())
	}
}

// Handlers de sesión/MFA sin claims responden 401, nunca panic.
func TestQAClaimsAusentes401SinPanic(t *testing.T) {
	recorder := httptest.NewRecorder()
	handlers.AuthHandler{}.Logout(recorder, httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("logout sin claims: código %d", recorder.Code)
	}
	// Con sesión válida pero sin CSRF: 403 y no revoca (Users nil
	// tronaría si llegara a RevokeByJTI).
	chain := middleware.Authenticator{JWT: qaJWT}.Handler(http.HandlerFunc(handlers.AuthHandler{}.Logout))
	reqLogout := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	reqLogout.Header.Set("Authorization", "Bearer "+qaToken(t, "contador"))
	recorder = httptest.NewRecorder()
	chain.ServeHTTP(recorder, reqLogout)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("logout con sesión sin CSRF: código %d cuerpo %s", recorder.Code, recorder.Body.String())
	}
	recorder = httptest.NewRecorder()
	handlers.AuthHandler{}.Me(recorder, httptest.NewRequest(http.MethodGet, "/api/me", nil))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("me sin claims: código %d", recorder.Code)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/auth/mfa/confirm", strings.NewReader(`{"code":"123456"}`))
	req.Header.Set("Content-Type", "application/json")
	recorder = httptest.NewRecorder()
	handlers.ActivationHandler{}.MFAConfirm(recorder, req)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("mfa confirm sin claims: código %d cuerpo %s", recorder.Code, recorder.Body.String())
	}
}
