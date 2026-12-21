package middleware_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"expense-reconciler-go/internal/infrastructure/http/middleware"
)

func TestJSONBodyLimitPayloadGrandeResponde413YDrena(t *testing.T) {
	called := false
	h := middleware.JSONBodyLimit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusUnauthorized)
	}))
	body := `{"x":"` + strings.Repeat("A", 1024*1024) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/documents/manual", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge || called {
		t.Fatalf("payload >1MiB debe dar 413 sin llegar a auth/handler: code=%d called=%v", rec.Code, called)
	}
	if rest, _ := io.ReadAll(req.Body); len(rest) != 0 {
		t.Fatalf("el cuerpo debe quedar drenado para entregar el 413, quedaron %d bytes", len(rest))
	}
	if !strings.Contains(rec.Body.String(), "supera el límite de 1 MB") {
		t.Fatalf("error 413 en español esperado: %s", rec.Body.String())
	}
}

func TestJSONBodyLimitChunkedYLegitimo(t *testing.T) {
	var got string
	h := middleware.JSONBodyLimit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	// Chunked grande: sin Content-Length también 413 drenado.
	big := strings.Repeat("A", middleware.MaxJSONBodyBytes+100)
	req := httptest.NewRequest(http.MethodPost, "/api/documents/manual", strings.NewReader(big))
	req.ContentLength = -1
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("chunked >1MiB debe dar 413, dio %d", rec.Code)
	}
	if rest, _ := io.ReadAll(req.Body); len(rest) != 0 {
		t.Fatalf("chunked debe quedar drenado, quedaron %d bytes", len(rest))
	}
	// Chunked legítimo llega intacto al handler.
	req = httptest.NewRequest(http.MethodPost, "/api/documents/manual", strings.NewReader(`{"total_cents":100}`))
	req.ContentLength = -1
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || got != `{"total_cents":100}` {
		t.Fatalf("JSON legítimo debe pasar intacto: code=%d body=%q", rec.Code, got)
	}
	// Multipart grande no lo toca esta guarda: tiene límites propios.
	req = httptest.NewRequest(http.MethodPost, "/api/documents/upload", strings.NewReader(big))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("multipart no debe bloquearse por el límite JSON, dio %d", rec.Code)
	}
}

func loginHandler(calls *int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls++
		var req struct {
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Password == "correcta" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	})
}

func tryLogin(h http.Handler, email, password string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login",
		strings.NewReader(`{"email":"`+email+`","password":"`+password+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "192.0.2.10:12345"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestFailedLoginLimiter429SinBloquearOtraCuenta(t *testing.T) {
	calls := 0
	h := middleware.NewFailedLoginLimiter().Handler(loginHandler(&calls))
	for i := 1; i <= 10; i++ {
		rec := tryLogin(h, "stress-no-existe@demo.local", "falsa")
		want := http.StatusUnauthorized
		if i > 5 {
			want = http.StatusTooManyRequests
		}
		if rec.Code != want {
			t.Fatalf("intento falso %d: code=%d want=%d", i, rec.Code, want)
		}
		if i > 5 && rec.Header().Get("Retry-After") == "" {
			t.Fatal("429 debe traer Retry-After")
		}
	}
	if calls != 5 {
		t.Fatalf("tras 5 fallos no debe llegar al handler, calls=%d", calls)
	}
	// Otra cuenta legítima desde la misma IP sí entra.
	if rec := tryLogin(h, "admin@demo.local", "correcta"); rec.Code != http.StatusOK {
		t.Fatalf("login legítimo tras ataque a otra cuenta debe pasar, dio %d", rec.Code)
	}
}

func TestFailedLoginLimiterExitoLimpiaCuenta(t *testing.T) {
	calls := 0
	h := middleware.NewFailedLoginLimiter().Handler(loginHandler(&calls))
	for i := 0; i < 4; i++ {
		tryLogin(h, "admin@demo.local", "falsa")
	}
	if rec := tryLogin(h, "admin@demo.local", "correcta"); rec.Code != http.StatusOK {
		t.Fatalf("éxito antes del límite debe pasar, dio %d", rec.Code)
	}
	for i := 0; i < 4; i++ {
		if rec := tryLogin(h, "admin@demo.local", "falsa"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("tras éxito la cuenta parte de cero, intento %d dio %d", i+1, rec.Code)
		}
	}
}

func TestFailedLoginLimiterIPRotandoCorreos(t *testing.T) {
	calls := 0
	limiter := middleware.NewFailedLoginLimiter()
	limiter.AccountLimit = 100
	limiter.IPLimit = 3
	h := limiter.Handler(loginHandler(&calls))
	for i := 0; i < 3; i++ {
		tryLogin(h, "falso"+string(rune('a'+i))+"@demo.local", "falsa")
	}
	if rec := tryLogin(h, "otro@demo.local", "falsa"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("rotar correos debe chocar con el límite por IP, dio %d", rec.Code)
	}
}
