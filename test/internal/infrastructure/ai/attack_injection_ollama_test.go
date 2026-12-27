package ai_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"expense-reconciler-go/internal/infrastructure/ai"
)

func ollamaStubOne(t *testing.T, content string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": content}})
	}))
}

// Fuerte (prompt impreso en el ticket): el modelo devuelve moneda con
// script, folio enorme con CRLF, RFC/fecha inválidos y descripción
// enorme. Nada entra crudo: moneda/RFC/fecha se descartan a revisión y
// los textos quedan limpios y acotados.
func TestAttackInjectionOllamaCamposMaliciosos(t *testing.T) {
	fields := map[string]any{
		"issuer_rfc": "<script>alert(1)</script>", "issuer_name": strings.Repeat("E", 5000),
		"folio": "F1\r\nlinea forjada " + strings.Repeat("9", 5000), "issued_at": "2026-02-30",
		"subtotal": "100.00", "tax": "16.00", "iva": "16.00", "ieps": "0.00",
		"discount": "0.00", "total": "116.00", "currency": "<script>",
		"description": "=cmd|' /C calc'!A0 " + strings.Repeat("d", 5000),
	}
	raw, _ := json.Marshal(fields)
	srv := ollamaStubOne(t, string(raw))
	defer srv.Close()
	ext := ai.OllamaExtractor{URL: srv.URL, Model: "modelo-prueba"}
	got, err := ext.Extract(context.Background(), "ticket.jpg", "image/jpeg", []byte{0xff, 0xd8, 0xff, 0xd9})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Pending {
		t.Fatalf("campos inválidos deben ir a revisión: %+v", got)
	}
	if got.Currency != "MXN" || got.IssuerRFC != "" || got.IssuedAt != "" {
		t.Fatalf("moneda/RFC/fecha inválidos no se descartaron: %+v", got)
	}
	if len([]rune(got.IssuerName)) > 200 || len([]rune(got.Folio)) > 64 || len([]rune(got.Description)) > 1000 {
		t.Fatalf("textos sin tope: nombre=%d folio=%d descripcion=%d", len([]rune(got.IssuerName)), len([]rune(got.Folio)), len([]rune(got.Description)))
	}
	if strings.ContainsAny(got.Folio+got.Description+got.RawSnapshot+got.Reason, "\r\n") {
		t.Fatalf("CRLF en campos/motivo: %+v", got)
	}
}

// Un objeto en vez de monto ({"$gt":…}) no se guarda como texto: la
// lectura se rechaza y el comprobante queda pendiente de captura.
func TestAttackInjectionOllamaObjetoEnMonto(t *testing.T) {
	srv := ollamaStubOne(t, `{"issuer_name":"Café","subtotal":{"$gt":""},"total":"116.00","currency":"MXN"}`)
	defer srv.Close()
	ext := ai.OllamaExtractor{URL: srv.URL, Model: "modelo-prueba"}
	got, err := ext.Extract(context.Background(), "ticket.jpg", "image/jpeg", []byte{0xff, 0xd8, 0xff, 0xd9})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Pending || got.TotalCents != 0 {
		t.Fatalf("objeto en monto debió quedar pendiente sin total: %+v", got)
	}
}

// Redirección de Ollama: no se sigue (reenviaría las imágenes a otro host).
func TestAttackInjectionOllamaNoSigueRedireccion(t *testing.T) {
	var destino *httptest.Server
	llego := false
	destino = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		llego = true
		_ = json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": "{}"}})
	}))
	defer destino.Close()
	origen := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destino.URL+"/api/chat", http.StatusTemporaryRedirect)
	}))
	defer origen.Close()
	ext := ai.OllamaExtractor{URL: origen.URL, Model: "modelo-prueba"}
	got, err := ext.Extract(context.Background(), "ticket.jpg", "image/jpeg", []byte{0xff, 0xd8, 0xff, 0xd9})
	if err != nil {
		t.Fatal(err)
	}
	if llego || !got.Pending {
		t.Fatalf("la redirección no debió seguirse: llego=%v got=%+v", llego, got)
	}
}
