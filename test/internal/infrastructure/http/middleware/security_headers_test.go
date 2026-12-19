package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	middleware "expense-reconciler-go/internal/infrastructure/http/middleware"
)

// El visor del PDF original usa un iframe con URL blob:; sin frame-src
// blob: la CSP lo bloqueaba y el panel se veía en blanco.
func TestSecurityHeadersPermiteVisorPDFBlob(t *testing.T) {
	h := middleware.SecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	csp := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{"frame-src 'self' blob:", "img-src 'self' data: blob:", "object-src 'none'", "font-src 'self'", "style-src 'self' 'unsafe-inline'"} {
		if !strings.Contains(csp, want) {
			t.Fatalf("CSP sin %q: %s", want, csp)
		}
	}
	// El front usa la pila de fuentes del sistema; no se abre la CSP a
	// Google Fonts ni a ningún origen externo de fuentes o estilos.
	for _, forbidden := range []string{"fonts.googleapis.com", "fonts.gstatic.com"} {
		if strings.Contains(csp, forbidden) {
			t.Fatalf("CSP no debe permitir %q: %s", forbidden, csp)
		}
	}
}
