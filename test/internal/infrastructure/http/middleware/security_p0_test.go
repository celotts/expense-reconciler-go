package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"expense-reconciler-go/internal/infrastructure/http/middleware"
	"expense-reconciler-go/internal/infrastructure/security"
)

func p0OK(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }

func TestP0SameOriginGuard(t *testing.T) {
	h := middleware.SameOriginGuard(http.HandlerFunc(p0OK), false)
	cases := []struct {
		name, origin, fetchSite string
		want                    int
	}{
		{"sin origin pasa (Postman)", "", "", http.StatusOK},
		{"mismo origen pasa", "http://localhost:8083", "same-origin", http.StatusOK},
		{"otro origen bloquea", "https://evil.example", "", http.StatusForbidden},
		{"cross-site bloquea", "", "cross-site", http.StatusForbidden},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "/api/documents/manual", strings.NewReader("{}"))
		req.Host = "localhost:8083"
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if tc.fetchSite != "" {
			req.Header.Set("Sec-Fetch-Site", tc.fetchSite)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s: code=%d want=%d", tc.name, rec.Code, tc.want)
		}
	}
}

func TestP0RateLimitNormalizaIDs(t *testing.T) {
	h := middleware.NewRateLimiter(2, time.Minute).Handler(http.HandlerFunc(p0OK))
	ids := []string{
		"11111111-1111-4111-8111-111111111111",
		"22222222-2222-4222-8222-222222222222",
		"33333333-3333-4333-8333-333333333333",
	}
	for i, id := range ids {
		req := httptest.NewRequest(http.MethodGet, "/api/documents/"+id, nil)
		req.RemoteAddr = "192.0.2.20:12345"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		want := http.StatusOK
		if i == 2 {
			want = http.StatusTooManyRequests
		}
		if rec.Code != want {
			t.Fatalf("rotar id %d: code=%d want=%d", i, rec.Code, want)
		}
	}
}

func TestP0ResolveClientIPSoloConProxy(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	req.RemoteAddr = "192.0.2.30:12345"
	req.Header.Set("X-Forwarded-For", "198.51.100.9, 10.0.0.1")
	if got := middleware.ResolveClientIP(req, false); got != "192.0.2.30" {
		t.Fatalf("sin TrustProxy el XFF se ignora: %s", got)
	}
	if got := middleware.ResolveClientIP(req, true); got != "198.51.100.9" {
		t.Fatalf("con TrustProxy manda la primera IP del XFF: %s", got)
	}
	req.Header.Set("X-Forwarded-For", "no-es-ip")
	if got := middleware.ResolveClientIP(req, true); got != "192.0.2.30" {
		t.Fatalf("XFF inválido cae al socket: %s", got)
	}
}

func TestP0MultipartTopeGlobal(t *testing.T) {
	called := false
	h := middleware.JSONBodyLimit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodPost, "/api/documents/upload", strings.NewReader("x"))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	req.ContentLength = middleware.MaxMultipartBodyBytes + 1
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge || called {
		t.Fatalf("multipart declarado enorme debe dar 413 sin handler: code=%d called=%v", rec.Code, called)
	}
}

func TestP0AuthenticatedRateLimitPorUsuario(t *testing.T) {
	jwt := security.JWTManager{Secret: []byte("secreto-de-prueba-largo-para-jwt"), TTL: time.Hour}
	limiter := middleware.AuthenticatedRateLimiter(1, time.Minute)
	h := middleware.Authenticator{JWT: jwt}.Handler(limiter.Handler(http.HandlerFunc(p0OK)))
	try := func(subject, ip string) int {
		token, err := jwt.Issue(security.Claims{Subject: subject, TenantID: "t1", Role: "admin", JTI: "j-" + subject})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/documents/upload", nil)
		req.RemoteAddr = ip + ":12345"
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := try("u1", "192.0.2.40"); code != http.StatusOK {
		t.Fatalf("primera subida debe pasar: %d", code)
	}
	// Mismo usuario desde otra IP: sigue limitado (cuenta+empresa).
	if code := try("u1", "198.51.100.40"); code != http.StatusTooManyRequests {
		t.Fatalf("mismo usuario otra IP debe dar 429: %d", code)
	}
	// Otro usuario de la empresa no hereda el límite.
	if code := try("u2", "192.0.2.40"); code != http.StatusOK {
		t.Fatalf("otro usuario debe pasar: %d", code)
	}
}
