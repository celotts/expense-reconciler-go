package handlers_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"expense-reconciler-go/internal/infrastructure/http/handlers"
)

func TestRefreshExigeCSRFYCookieHttpOnly(t *testing.T) {
	h := handlers.AuthHandler{}

	req := httptest.NewRequest(http.MethodPost, "http://localhost:8083/api/auth/refresh", nil)
	rec := httptest.NewRecorder()
	h.Refresh(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("sin CSRF debe ser 403, fue %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "http://localhost:8083/api/auth/refresh", nil)
	req.AddCookie(&http.Cookie{Name: "gr_csrf", Value: "token-csrf"})
	req.Header.Set("X-CSRF-Token", "token-csrf")
	req.Header.Set("Origin", "http://localhost:8083")
	rec = httptest.NewRecorder()
	h.Refresh(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("con CSRF pero sin refresh debe ser 401, fue %d", rec.Code)
	}
	cookies := strings.Join(rec.Header().Values("Set-Cookie"), "\n")
	if !strings.Contains(cookies, "gr_refresh=") || !strings.Contains(cookies, "HttpOnly") ||
		!strings.Contains(cookies, "Secure") || !strings.Contains(cookies, "SameSite=Strict") {
		t.Fatalf("logout/refresh debe limpiar cookie segura: %s", cookies)
	}

	req = httptest.NewRequest(http.MethodPost, "http://localhost:8083/api/auth/refresh", nil)
	req.AddCookie(&http.Cookie{Name: "gr_csrf", Value: "token-csrf"})
	req.Header.Set("X-CSRF-Token", "token-csrf")
	req.Header.Set("Origin", "https://sitio-ajeno.example")
	rec = httptest.NewRecorder()
	h.Refresh(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Origin ajeno debe ser 403, fue %d", rec.Code)
	}
}
