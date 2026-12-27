package ai_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"

	ai "expense-reconciler-go/internal/infrastructure/ai"
)

const facturaTexto = `PAPELERIA DEL CENTRO SA DE CV
Factura CFDI 4.0
Emisor: PAPELERIA DEL CENTRO SA DE CV
RFC emisor: PCE120315AB1
Receptor: EMPRESA DEMO SA DE CV
RFC receptor: EDE200101XY9
Folio: A-1042
Fecha: 2026-12-10T09:30:00
Folio fiscal: 12345678-1234-1234-1234-1234567890AB
Forma de pago: 03 Transferencia
Metodo de pago: PUE
Uso CFDI: G03 Gastos en general
Moneda: MXN

Concepto                         Importe
Hojas carta paquete                  500.00
Tinta impresora                      362.07

Subtotal:                            862.07
IVA 16%:                             137.93
Total:                              1,000.00
Cantidad con letra: MIL PESOS 00/100 MXN`

func TestParseInvoiceTextFactura(t *testing.T) {
	out, ok := ai.ParseInvoiceText(facturaTexto)
	// Factura PDF nunca auto-valida: montos leídos, pero Pending.
	if !ok || !out.Pending || out.Provenance == "" || out.RawSnapshot == "" {
		t.Fatalf("ok=%v pending=%v reason=%q", ok, out != nil && out.Pending, out.Reason)
	}
	if out.TotalCents != 100000 || out.SubtotalCents != 86207 || out.TaxCents != 13793 {
		t.Fatalf("montos sub=%d tax=%d total=%d", out.SubtotalCents, out.TaxCents, out.TotalCents)
	}
	if out.IssuerRFC != "PCE120315AB1" || out.ReceiverRFC != "EDE200101XY9" {
		t.Fatalf("rfc emisor=%q receptor=%q", out.IssuerRFC, out.ReceiverRFC)
	}
	if out.Folio != "A-1042" || out.IssuedAt != "2026-12-10" || out.Kind != "factura" {
		t.Fatalf("folio=%q fecha=%q kind=%q", out.Folio, out.IssuedAt, out.Kind)
	}
	if out.UUID == "" || out.PaymentMethod != "PUE" || out.PaymentForm != "03" || out.CFDIUse != "G03" {
		t.Fatalf("uuid=%q forma=%q metodo=%q uso=%q", out.UUID, out.PaymentForm, out.PaymentMethod, out.CFDIUse)
	}
}

func TestParseInvoiceTextTotalSiguienteLineaYFechaLarga(t *testing.T) {
	text := `RESTAURANTE LA ESQUINA
RFC: RLE150620QW3
Folio: 88
Fecha de emision: 5 de diciembre de 2026
Consumo alimentos viaticos
Subtotal
       431.03
IVA
        68.97
Total a pagar
       500.00`
	out, ok := ai.ParseInvoiceText(text)
	if !ok || out.TotalCents != 50000 || out.SubtotalCents != 43103 || out.TaxCents != 6897 {
		t.Fatalf("ok=%v out=%+v", ok, out)
	}
	if out.IssuedAt != "2026-12-05" || out.IssuerRFC != "RLE150620QW3" {
		t.Fatalf("fecha=%q rfc=%q", out.IssuedAt, out.IssuerRFC)
	}
}

func TestParseInvoiceTextSinTotalConservaParcial(t *testing.T) {
	text := strings.Replace(facturaTexto, "Total:                              1,000.00", "Total de impuestos trasladados:      137.93", 1)
	out, ok := ai.ParseInvoiceText(text)
	if !ok || !out.Pending || out.TotalCents != 0 {
		t.Fatalf("ok=%v out=%+v", ok, out)
	}
	if out.IssuerRFC == "" || out.Folio == "" || !strings.Contains(out.Reason, "no se encontró un total") {
		t.Fatalf("parcial perdido: %+v", out)
	}
}

func TestParseInvoiceTextEscaneadoSinTexto(t *testing.T) {
	if _, ok := ai.ParseInvoiceText("  \n\f "); ok {
		t.Fatal("texto vacío no debe parsear")
	}
}

// makeTextPDF arma un PDF mínimo de una página con texto embebido.
func makeTextPDF(lines []string) []byte {
	var content strings.Builder
	content.WriteString("BT /F1 11 Tf 50 760 Td 14 TL\n")
	for i, l := range lines {
		esc := strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`).Replace(l)
		if i > 0 {
			content.WriteString("T*\n")
		}
		fmt.Fprintf(&content, "(%s) Tj\n", esc)
	}
	content.WriteString("ET")
	stream := content.String()
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	return assemblePDF(objs)
}

// makeImagePDF arma un PDF sin texto (solo un rectángulo): simula escaneado.
func makeImagePDF() []byte {
	stream := "0 0 0 rg 50 50 500 700 re f"
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
	}
	return assemblePDF(objs)
}

func assemblePDF(objs []string) []byte {
	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF", len(objs)+1, xref)
	return []byte(b.String())
}

func TestExtractPDFTextoSinOllama(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("sin pdftotext")
	}
	pdf := makeTextPDF(strings.Split(facturaTexto, "\n"))
	ext := ai.OllamaExtractor{URL: "off", Model: "qwen3.5:4b"}
	out, err := ext.Extract(context.Background(), "factura_mx_01_papeleria.pdf", "application/pdf", pdf)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Pending || out.TotalCents != 100000 || out.IssuerRFC != "PCE120315AB1" {
		t.Fatalf("out=%+v", out)
	}
}

func ollamaStubSeq(t *testing.T, responses []string, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Images []string `json:"images"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		// El primer mensaje es system (anti prompt-injection, sin
		// imágenes); las imágenes van en el mensaje user.
		withImages := false
		for _, m := range req.Messages {
			if len(m.Images) > 0 {
				withImages = true
			}
		}
		if !withImages {
			t.Error("la petición a Ollama no llevó imágenes")
		}
		i := int(calls.Add(1)) - 1
		if i >= len(responses) {
			i = len(responses) - 1
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"message":{"content":%s}}`, jsonString(responses[i]))
	}))
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestExtractPDFEscaneadoVaAOllamaConReintento(t *testing.T) {
	if _, err := exec.LookPath("pdftoppm"); err != nil {
		t.Skip("sin pdftoppm")
	}
	var calls atomic.Int32
	// Primer intento sin total; segundo con montos como número JSON.
	srv := ollamaStubSeq(t, []string{
		`{"issuer_rfc":"STI180101AA1","issuer_name":"SERVICIOS TI","folio":"77","issued_at":"2026-12-01","subtotal":"","tax":"","discount":"","total":"","currency":"MXN","description":""}`,
		`{"issuer_rfc":"STI180101AA1","issuer_name":"SERVICIOS TI","folio":"77","issued_at":"2026-12-01","subtotal":1000.00,"tax":160.00,"discount":0,"total":1160.00,"currency":"MXN","description":"Soporte"}`,
	}, &calls)
	defer srv.Close()
	ext := ai.OllamaExtractor{URL: srv.URL, Model: "qwen3.5:4b"}
	out, err := ext.Extract(context.Background(), "factura_mx_02_servicios_ti.pdf", "application/pdf", makeImagePDF())
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("llamadas=%d, esperaba reintento", calls.Load())
	}
	if !out.Pending || out.TotalCents != 116000 || out.IssuerRFC != "STI180101AA1" || out.Kind != "factura" || out.RawSnapshot == "" {
		t.Fatalf("out=%+v", out)
	}
}

func TestExtractPDFEscaneadoSinTotalMotivoPreciso(t *testing.T) {
	if _, err := exec.LookPath("pdftoppm"); err != nil {
		t.Skip("sin pdftoppm")
	}
	var calls atomic.Int32
	srv := ollamaStubSeq(t, []string{
		`{"issuer_rfc":"RLE150620QW3","issuer_name":"RESTAURANTE","folio":"9","issued_at":"2026-12-05","total":""}`,
	}, &calls)
	defer srv.Close()
	ext := ai.OllamaExtractor{URL: srv.URL, Model: "qwen3.5:4b"}
	out, err := ext.Extract(context.Background(), "factura_mx_03_restaurante_viaticos.pdf", "application/pdf", makeImagePDF())
	if err != nil {
		t.Fatal(err)
	}
	if !out.Pending || out.TotalCents != 0 || out.IssuerRFC != "RLE150620QW3" {
		t.Fatalf("out=%+v", out)
	}
	if !strings.Contains(out.Reason, "dos intentos") || !strings.Contains(out.Reason, "qwen3.5:4b") {
		t.Fatalf("motivo impreciso: %q", out.Reason)
	}
}

func TestExtractIAnoAjustaMasDeUnCentavo(t *testing.T) {
	var calls atomic.Int32
	// Subtotal+IVA = 1160 pero TOTAL impreso leído 1200: diferencia $40.
	// No se ajusta el IVA ni el subtotal; queda crudo en revisión.
	srv := ollamaStubSeq(t, []string{
		`{"issuer_rfc":"STI180101AA1","issuer_name":"TIENDA","folio":"1","issued_at":"2026-12-01","subtotal":"1000.00","tax":"160.00","discount":"0","total":"1200.00","currency":"MXN","description":""}`,
	}, &calls)
	defer srv.Close()
	ext := ai.OllamaExtractor{URL: srv.URL, Model: "qwen3.5:4b"}
	out, err := ext.Extract(context.Background(), "ticket.jpg", "image/jpeg", []byte{0xFF, 0xD8, 0xFF, 0x00})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Pending || out.SubtotalCents != 100000 || out.TaxCents != 16000 || out.TotalCents != 120000 ||
		out.Provenance == "" || !strings.Contains(out.RawSnapshot, "total=1200.00") {
		t.Fatalf("no debió ajustar: %+v", out)
	}
}
