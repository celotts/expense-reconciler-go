package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// El visor del PDF original usa un iframe con URL blob:; sin frame-src
// blob: la CSP lo bloqueaba y el panel se veía en blanco.
func TestSecurityHeadersPermiteVisorPDFBlob(t *testing.T) {
	h := SecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	csp := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{"frame-src 'self' blob:", "img-src 'self' data: blob:", "object-src 'none'"} {
		if !strings.Contains(csp, want) {
			t.Fatalf("CSP sin %q: %s", want, csp)
		}
	}
}
