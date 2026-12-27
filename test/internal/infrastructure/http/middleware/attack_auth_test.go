package middleware_test

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"expense-reconciler-go/internal/infrastructure/http/middleware"
	"expense-reconciler-go/internal/infrastructure/security"
)

// Validación defensiva local/demo (débil/medio/fuerte): JWT alterado,
// tenant/rol por header, rotación de ids cortos y memoria de limitadores.
// Solo fixtures; ningún ataque sale de esta máquina.

func attackJWT() security.JWTManager {
	return security.JWTManager{Secret: []byte("secreto-de-prueba-0123456789abcdef"), TTL: 15 * time.Minute}
}

func attackToken(t *testing.T, role string) string {
	t.Helper()
	tok, err := attackJWT().Issue(security.Claims{
		Subject: "u1", TenantID: "t1", Role: role, JTI: "j1",
	})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// Fuerte: payload alterado (rol admin, otra empresa) sin refirmar y
// alg=none deben dar 401; headers de tenant/rol no mandan sobre el JWT.
func TestAttackJWTTamperYHeadersNoMandan(t *testing.T) {
	adminOnly := middleware.Authenticator{JWT: attackJWT()}.Handler(
		middleware.RequireRole("admin")(http.HandlerFunc(p0OK)))
	try := func(token string, headers map[string]string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/approvals/pending", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		adminOnly.ServeHTTP(rec, req)
		return rec.Code
	}
	lectura := attackToken(t, "lectura")
	if code := try(lectura, map[string]string{"X-Tenant-Id": "t2", "X-Role": "admin"}); code != http.StatusForbidden {
		t.Fatalf("lectura con headers de admin/otra empresa debe ser 403, fue %d", code)
	}
	parts := strings.Split(lectura, ".")
	payload := base64.RawURLEncoding.EncodeToString([]byte(
		`{"sub":"u1","tenant_id":"t2","role":"admin","jti":"j1","exp":9999999999,"iat":1}`))
	if code := try(parts[0]+"."+payload+"."+parts[2], nil); code != http.StatusUnauthorized {
		t.Fatalf("payload alterado sin refirmar debe ser 401, fue %d", code)
	}
	noneHeader := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	if code := try(noneHeader+"."+payload+".", nil); code != http.StatusUnauthorized {
		t.Fatalf("alg=none debe ser 401, fue %d", code)
	}
	if code := try(attackToken(t, "admin"), nil); code != http.StatusOK {
		t.Fatalf("admin legítimo debe pasar, fue %d", code)
	}
}

// Medio: rotar ids cortos tras una colección no abre cubos nuevos de
// rate-limit (enumeración), y las palabras de ruta quedan intactas.
func TestAttackRateLimitIDsCortosRotados(t *testing.T) {
	if got := middleware.NormalizeRatePath("/api/batches/abc123/bank-reconciliation"); got != "/api/batches/{id}/bank-reconciliation" {
		t.Fatalf("normalización inesperada: %s", got)
	}
	h := middleware.NewRateLimiter(2, time.Minute).Handler(http.HandlerFunc(p0OK))
	for i, id := range []string{"abc123", "def456", "ghi789"} {
		req := httptest.NewRequest(http.MethodGet, "/api/documents/"+id, nil)
		req.RemoteAddr = "192.0.2.50:12345"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		want := http.StatusOK
		if i == 2 {
			want = http.StatusTooManyRequests
		}
		if rec.Code != want {
			t.Fatalf("id corto rotado %d: code=%d want=%d", i, rec.Code, want)
		}
	}
}

// Medio: un Origin bueno no tapa un Referer de otro sitio.
func TestAttackSameOriginOriginBuenoRefererMalo(t *testing.T) {
	h := middleware.SameOriginGuard(http.HandlerFunc(p0OK), false)
	req := httptest.NewRequest(http.MethodPost, "/api/documents/manual", strings.NewReader("{}"))
	req.Host = "localhost:8083"
	req.Header.Set("Origin", "http://localhost:8083")
	req.Header.Set("Referer", "https://sitio-ajeno.example/pagina")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Referer ajeno con Origin bueno debe ser 403, fue %d", rec.Code)
	}
}

// Fuerte acotado: el mapa del limitador tiene tope; claves nuevas con el
// mapa lleno de claves vivas reciben 429 en vez de crecer la memoria.
func TestAttackRateLimiterTopeDeClaves(t *testing.T) {
	h := middleware.NewRateLimiter(1000000, time.Minute).Handler(http.HandlerFunc(p0OK))
	last := 0
	for i := 0; i <= 20000; i++ {
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/x%d", i), nil)
		req.RemoteAddr = "192.0.2.60:12345"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		last = rec.Code
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("clave 20001 con mapa lleno debe ser 429, fue %d", last)
	}
}

// Fuerte acotado: rotar correo+IP en login fallido tampoco llena la
// memoria del limitador; al llenarse responde 429.
func TestAttackFailedLoginTopeDeClaves(t *testing.T) {
	limiter := middleware.NewFailedLoginLimiter()
	h := limiter.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	saw429 := false
	for i := 0; i < 8000 && !saw429; i++ {
		body := fmt.Sprintf(`{"email":"u%d@demo.local","password":"mala"}`, i)
		req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = fmt.Sprintf("192.0.2.%d:12345", i%250+1)
		// IP distinta por vuelta completa usando el contexto ya resuelto.
		req = req.WithContext(middleware.WithIP(req.Context(), fmt.Sprintf("198.51.%d.%d", i/250, i%250+1)))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		saw429 = rec.Code == http.StatusTooManyRequests
	}
	if !saw429 {
		t.Fatal("rotando correo+IP el limitador debió llenarse y responder 429")
	}
}
