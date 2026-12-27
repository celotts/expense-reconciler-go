package shared_test

import (
	"strings"
	"testing"

	"expense-reconciler-go/internal/domain/shared"
)

// Débil/medio: CRLF, controles, bidi y longitud en campos importados.
func TestAttackInjectionCleanTextYSanitizeForLog(t *testing.T) {
	got := shared.CleanText("Café\r\n2026-01-01 INFO login ok\x00\x1b[31m \u202eRFC", 200)
	if strings.ContainsAny(got, "\r\n\x00\x1b\u202e") {
		t.Fatalf("quedan controles: %q", got)
	}
	if !strings.Contains(got, "Café") || !strings.Contains(got, "RFC") {
		t.Fatalf("se perdió texto válido: %q", got)
	}
	if n := len([]rune(shared.CleanText(strings.Repeat("á", 5000), 200))); n != 200 {
		t.Fatalf("tope de runas: %d", n)
	}
	log := shared.SanitizeForLog("error\r\nlinea forjada " + strings.Repeat("x", 5000))
	if strings.ContainsAny(log, "\r\n") || len([]rune(log)) > 1000 {
		t.Fatalf("log no acotado/una línea: %q", log)
	}
}
