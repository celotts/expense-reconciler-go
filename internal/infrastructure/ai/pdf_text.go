package ai

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"expense-reconciler-go/internal/application/ports"
	"expense-reconciler-go/internal/domain/shared"
)

// Lectura de PDF de factura/comprobante:
//  1. Texto embebido con pdftotext + parser determinista (sin IA). Las
//     facturas PDF generadas por sistemas traen el texto; mandárselas a un
//     modelo de visión como foto de la primera página pierde el total.
//  2. Solo si no hay texto útil (PDF escaneado) se rinde a imagen y va a
//     Ollama (ver ollama_extractor.go).

const maxPDFTextBytes = 2 << 20

func isPDF(fileName, mime string, data []byte) bool {
	return strings.EqualFold(filepath.Ext(fileName), ".pdf") ||
		strings.Contains(strings.ToLower(mime), "pdf") ||
		bytes.HasPrefix(data, []byte("%PDF-"))
}

// extractPDFText devuelve el texto embebido (todas las páginas, -layout).
// Sin texto (escaneado) devuelve "" sin error.
func extractPDFText(ctx context.Context, data []byte) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "pdftext-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	in := filepath.Join(dir, "comprobante.pdf")
	if err := os.WriteFile(in, data, 0o600); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "pdftotext", "-layout", "-enc", "UTF-8", in, "-")
	var buf bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &buf, limit: maxPDFTextBytes}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("pdftotext: %v", err)
	}
	return buf.String(), nil
}

type limitedWriter struct {
	w     *bytes.Buffer
	limit int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.w.Len() < l.limit {
		room := l.limit - l.w.Len()
		if len(p) > room {
			l.w.Write(p[:room])
		} else {
			l.w.Write(p)
		}
	}
	return len(p), nil // descarta el exceso sin romper el proceso
}

var (
	rfcRe   = regexp.MustCompile(`\b[A-ZÑ&]{3,4}[0-9]{6}[A-Z0-9]{3}\b`)
	uuidRe  = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	moneyRe = regexp.MustCompile(`\$?\s*-?\(?[0-9]{1,3}(?:,[0-9]{3})*(?:\.[0-9]{2})\)?|\$?\s*-?[0-9]+\.[0-9]{2}`)
)

// fold quita acentos y pasa a minúsculas para buscar etiquetas.
func fold(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch r {
		case 'á':
			r = 'a'
		case 'é':
			r = 'e'
		case 'í':
			r = 'i'
		case 'ó':
			r = 'o'
		case 'ú', 'ü':
			r = 'u'
		case 'ñ':
			r = 'n'
		}
		b.WriteRune(r)
	}
	return b.String()
}

func parseMoney(s string) int64 {
	c, err := shared.ParseDecimal(strings.TrimSpace(s))
	if err != nil {
		return 0
	}
	return int64(c)
}

// amountAfter busca el primer monto después de la etiqueta en la línea;
// si la línea solo trae la etiqueta (columnas de -layout), mira las
// siguientes dos líneas.
func amountAfter(lines []string, i int, labelEnd int) int64 {
	if m := moneyRe.FindString(lines[i][labelEnd:]); m != "" {
		if v := parseMoney(m); v != 0 {
			return v
		}
	}
	for j := i + 1; j < len(lines) && j <= i+2; j++ {
		// Si la siguiente línea trae otra etiqueta de totales, no es el monto.
		f := fold(lines[j])
		if strings.Contains(f, "subtotal") || strings.Contains(f, "total") ||
			strings.Contains(f, "iva") || strings.Contains(f, "descuento") {
			break
		}
		if m := moneyRe.FindString(lines[j]); m != "" {
			if v := parseMoney(m); v != 0 {
				return v
			}
		}
	}
	return 0
}

// labeledAmounts junta candidatos (línea, monto) para etiquetas dadas.
// reject descarta líneas que contienen esas palabras (p. ej. "total de
// impuestos" no es el total a pagar, "subtotal" no es "total").
func labeledAmounts(lines []string, labels []string, reject []string) []int64 {
	var out []int64
	for i, line := range lines {
		f := fold(line)
		skip := false
		for _, r := range reject {
			if strings.Contains(f, r) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		for _, label := range labels {
			idx := strings.Index(f, label)
			if idx < 0 {
				continue
			}
			// La etiqueta debe ser palabra completa al inicio del tramo:
			// "total" dentro de "subtotal" ya lo descarta reject, pero
			// "totales" o "totalmente" no cuentan.
			after := idx + len(label)
			if after < len(f) {
				r := rune(f[after])
				if unicode.IsLetter(r) {
					continue
				}
			}
			if v := amountAfter(lines, i, min(after, len(line))); v > 0 {
				out = append(out, v)
			}
			break
		}
	}
	return out
}

func pickAmount(cands []int64, squares func(int64) bool) int64 {
	if len(cands) == 0 {
		return 0
	}
	for _, c := range cands {
		if squares != nil && squares(c) {
			return c
		}
	}
	return cands[len(cands)-1] // el bloque de totales va al final
}

var monthsES = map[string]int{
	"enero": 1, "febrero": 2, "marzo": 3, "abril": 4, "mayo": 5, "junio": 6,
	"julio": 7, "agosto": 8, "septiembre": 9, "setiembre": 9, "octubre": 10,
	"noviembre": 11, "diciembre": 12,
	"ene": 1, "feb": 2, "mar": 3, "abr": 4, "may": 5, "jun": 6, "jul": 7,
	"ago": 8, "sep": 9, "oct": 10, "nov": 11, "dic": 12,
}

func validDate(y, m, d int) string {
	if y < 2000 || y > 2100 || m < 1 || m > 12 || d < 1 || d > 31 {
		return ""
	}
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	if t.Year() != y || int(t.Month()) != m || t.Day() != d {
		return ""
	}
	return fmt.Sprintf("%04d-%02d-%02d", y, m, d)
}

func parseInvoiceDate(text string) string {
	// Prioriza la línea con etiqueta Fecha; si no, la primera fecha válida.
	lines := strings.Split(text, "\n")
	var ordered []string
	for _, l := range lines {
		if strings.Contains(fold(l), "fecha") {
			ordered = append(ordered, l)
		}
	}
	ordered = append(ordered, lines...)
	iso := regexp.MustCompile(`\b(20[0-9]{2})[-/](0?[1-9]|1[0-2])[-/](0?[1-9]|[12][0-9]|3[01])(?:[T ]|$)`)
	dmy := regexp.MustCompile(`\b(0?[1-9]|[12][0-9]|3[01])[-/](0?[1-9]|1[0-2])[-/](20[0-9]{2})\b`)
	long := regexp.MustCompile(`(?i)\b([0-9]{1,2})\s+de\s+([a-záéíóú]+)\s+de\s+(20[0-9]{2})\b`)
	for _, l := range ordered {
		if m := iso.FindStringSubmatch(l); m != nil {
			if d := validDate(atoi(m[1]), atoi(m[2]), atoi(m[3])); d != "" {
				return d
			}
		}
		if m := dmy.FindStringSubmatch(l); m != nil {
			if d := validDate(atoi(m[3]), atoi(m[2]), atoi(m[1])); d != "" {
				return d
			}
		}
		if m := long.FindStringSubmatch(l); m != nil {
			if mo, ok := monthsES[fold(m[2])]; ok {
				if d := validDate(atoi(m[3]), mo, atoi(m[1])); d != "" {
					return d
				}
			}
		}
	}
	return ""
}

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

// parseInvoiceText extrae los campos de una factura/comprobante desde su
// texto embebido. Devuelve ok=false si no hay texto útil; si hay texto pero
// falta el total, devuelve lo que sí encontró con Pending=true para que el
// llamador intente la imagen y, si tampoco, conserve emisor/folio/fecha.
func parseInvoiceText(text string) (*ports.Extracted, bool) {
	trimmed := strings.TrimSpace(text)
	if len([]rune(trimmed)) < 40 {
		return nil, false
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := &ports.Extracted{Kind: "factura", Currency: "MXN"}

	// RFC: emisor tras su etiqueta; receptor tras la suya; si no hay
	// etiquetas, el primer RFC es el emisor y el segundo el receptor.
	var rfcs []string
	for i, line := range lines {
		f := fold(line)
		found := rfcRe.FindAllString(strings.ToUpper(line), -1)
		// La etiqueta puede estar en la línea anterior (columnas).
		ctx := f
		if i > 0 {
			ctx = fold(lines[i-1]) + " " + f
		}
		for _, r := range found {
			rfcs = append(rfcs, r)
			if strings.Contains(ctx, "receptor") && out.ReceiverRFC == "" {
				out.ReceiverRFC = r
			} else if (strings.Contains(ctx, "emisor") || strings.Contains(ctx, "expedido")) && out.IssuerRFC == "" {
				out.IssuerRFC = r
			}
		}
	}
	if out.IssuerRFC == "" && len(rfcs) > 0 {
		out.IssuerRFC = rfcs[0]
	}
	if out.ReceiverRFC == "" && len(rfcs) > 1 {
		for _, r := range rfcs {
			if r != out.IssuerRFC {
				out.ReceiverRFC = r
				break
			}
		}
	}
	out.IssuerName = issuerName(lines)
	if m := uuidRe.FindString(text); m != "" {
		out.UUID = strings.ToUpper(m)
	}
	out.Folio = invoiceFolio(lines)
	out.IssuedAt = parseInvoiceDate(text)
	if strings.Contains(fold(text), "moneda: usd") || strings.Contains(fold(text), "moneda usd") {
		out.Currency = "USD"
	}
	out.PaymentMethod = labeledCode(lines, []string{"metodo de pago", "metodo pago"}, []string{"PUE", "PPD"})
	out.PaymentForm = labeledCode(lines, []string{"forma de pago", "forma pago"}, nil)
	out.CFDIUse = labeledCode(lines, []string{"uso cfdi", "uso del cfdi"}, nil)

	subtotal := pickAmount(labeledAmounts(lines,
		[]string{"subtotal", "sub total", "importe neto"}, nil), nil)
	discount := pickAmount(labeledAmounts(lines,
		[]string{"descuento"}, nil), nil)
	iva := pickAmount(labeledAmounts(lines,
		[]string{"iva", "i.v.a."}, []string{"retencion", "retenido", "acreditable", "no acreditable"}), nil)
	ieps := pickAmount(labeledAmounts(lines,
		[]string{"ieps", "i.e.p.s."}, []string{"retencion", "retenido"}), nil)
	retISR := pickAmount(labeledAmounts(lines,
		[]string{"retencion isr", "isr retenido", "ret. isr"}, nil), nil)
	retIVA := pickAmount(labeledAmounts(lines,
		[]string{"retencion iva", "iva retenido", "ret. iva"}, nil), nil)
	tax := iva + ieps
	if tax == 0 {
		tax = pickAmount(labeledAmounts(lines,
			[]string{"impuestos trasladados", "total impuestos", "impuestos"},
			[]string{"retenid"}), nil)
	}
	totalCands := labeledAmounts(lines,
		[]string{"total a pagar", "importe total", "gran total", "total"},
		[]string{"subtotal", "sub total", "total de impuestos", "total impuestos",
			"impuestos trasladados", "total trasladado", "total retenido",
			"cantidad con letra", "importe con letra", "total de conceptos",
			"total conceptos", "total unidades", "total articulos"})
	total := pickAmount(totalCands, func(c int64) bool {
		if subtotal == 0 {
			return false
		}
		diff := subtotal + tax - discount - retISR - retIVA - c
		return diff >= -1 && diff <= 1 // cuadra solo dentro de 1 centavo; $1 de tolerancia elegía totales falsos
	})

	out.SubtotalCents, out.TaxCents, out.DiscountCents = subtotal, tax, discount
	out.IVACents, out.IEPSCents = iva, ieps
	out.RetentionISRCents, out.RetentionIVACents = retISR, retIVA
	out.TotalCents = total
	out.Provenance = "pdf_texto_embebido"
	out.RawSnapshot = fmt.Sprintf("subtotal=%d iva=%d ieps=%d descuento=%d ret_isr=%d ret_iva=%d total=%d uuid=%s folio=%s fecha=%s (centavos, tal como se leyeron)",
		subtotal, iva, ieps, discount, retISR, retIVA, total, out.UUID, out.Folio, out.IssuedAt)
	if total > 0 {
		// Factura PDF: nunca auto-valida ni es deducible por sí sola,
		// aunque cuadre. No se deriva subtotal ni IVA que no vengan
		// etiquetados: lo que falta se captura contra el XML/original.
		var falta []string
		if subtotal == 0 {
			falta = append(falta, "no se leyó subtotal etiquetado (no se derivó del total)")
		}
		if tax == 0 && subtotal > 0 && subtotal < total {
			falta = append(falta, "no se leyó IVA/IEPS etiquetado (no se derivó la diferencia como IVA)")
		}
		if subtotal > 0 {
			if diff := subtotal + tax - discount - retISR - retIVA - total; diff > 1 || diff < -1 {
				falta = append(falta, fmt.Sprintf("subtotal+impuestos-descuento-retenciones no cuadra con el total (diferencia de $%.2f); no se ajustó ningún monto", float64(diff)/100))
			}
		}
		out.Pending = true
		out.Reason = "Factura PDF leída de su texto embebido, sin IA: requiere revisión contra el XML CFDI/SAT antes de validar; por el PDF solo no es deducible."
		if len(falta) > 0 {
			out.Reason += " Además: " + strings.Join(falta, "; ") + "."
		}
		return out, true
	}
	out.Pending = true
	out.Reason = "El PDF trae texto, pero no se encontró un total etiquetado (Total/Importe total) en él."
	return out, true
}

func issuerName(lines []string) string {
	clean := func(s string) string {
		s = strings.TrimSpace(s)
		s = strings.Trim(s, ":-|")
		return strings.TrimSpace(s)
	}
	for i, line := range lines {
		f := fold(line)
		for _, label := range []string{"razon social del emisor", "nombre del emisor", "emisor:"} {
			if idx := strings.Index(f, label); idx >= 0 {
				rest := clean(line[min(idx+len(label), len(line)):])
				if rest != "" && !rfcRe.MatchString(strings.ToUpper(rest)) {
					return rest
				}
				if i+1 < len(lines) {
					if n := clean(lines[i+1]); n != "" && !rfcRe.MatchString(strings.ToUpper(n)) {
						return n
					}
				}
			}
		}
	}
	// Encabezado típico: primera línea con letras, sin RFC ni "factura".
	for _, line := range lines[:min(6, len(lines))] {
		n := clean(line)
		f := fold(n)
		if len([]rune(n)) < 4 || rfcRe.MatchString(strings.ToUpper(n)) {
			continue
		}
		if strings.Contains(f, "factura") || strings.Contains(f, "cfdi") ||
			strings.Contains(f, "comprobante") || strings.Contains(f, "folio") ||
			strings.Contains(f, "fecha") || strings.Contains(f, "rfc") {
			continue
		}
		return n
	}
	return ""
}

func invoiceFolio(lines []string) string {
	// Folio fiscal es el UUID, no el folio; se evita esa etiqueta.
	re := regexp.MustCompile(`(?i)\b(?:serie\s*y\s*folio|folio|factura\s*(?:no\.?|num\.?|#)?|no\.?\s*de\s*factura)\s*[:#]?\s*([A-Za-z]{0,4}-?[0-9]{1,12})\b`)
	for _, line := range lines {
		if strings.Contains(fold(line), "folio fiscal") {
			continue
		}
		if m := re.FindStringSubmatch(line); m != nil {
			return m[1]
		}
	}
	return ""
}

func labeledCode(lines []string, labels, allowed []string) string {
	for _, line := range lines {
		f := fold(line)
		for _, label := range labels {
			idx := strings.Index(f, label)
			if idx < 0 {
				continue
			}
			rest := strings.TrimSpace(line[min(idx+len(label), len(line)):])
			rest = strings.Trim(rest, ":- ")
			if rest == "" {
				continue
			}
			code := strings.Fields(rest)[0]
			code = strings.Trim(code, ":-.,")
			if allowed != nil {
				for _, a := range allowed {
					if strings.EqualFold(code, a) {
						return a
					}
				}
				continue
			}
			if len(code) <= 4 {
				return strings.ToUpper(code)
			}
		}
	}
	return ""
}

// mergeExtracted completa dst con los campos no vacíos de src (sin pisar).
// Si ambas fuentes leyeron total/UUID y difieren por más de 1 centavo,
// no se elige en silencio: queda en revisión con ambas lecturas.
func mergeExtracted(dst, src *ports.Extracted) {
	if dst == nil || src == nil {
		return
	}
	if dst.TotalCents > 0 && src.TotalCents > 0 {
		if diff := dst.TotalCents - src.TotalCents; diff > 1 || diff < -1 {
			dst.Pending = true
			dst.Reason = strings.TrimSpace(dst.Reason + fmt.Sprintf(" Conflicto de lectura: una fuente leyó total $%.2f y otra $%.2f; confirma contra el original.", float64(dst.TotalCents)/100, float64(src.TotalCents)/100))
		}
	}
	if dst.UUID != "" && src.UUID != "" && !strings.EqualFold(dst.UUID, src.UUID) {
		dst.Pending = true
		dst.Reason = strings.TrimSpace(dst.Reason + " Conflicto de lectura: dos UUID distintos entre fuentes; confirma contra el XML.")
	}
	if dst.Provenance == "" {
		dst.Provenance = src.Provenance
	} else if src.Provenance != "" && dst.Provenance != src.Provenance {
		dst.Provenance += "+" + src.Provenance
	}
	if dst.RawSnapshot == "" {
		dst.RawSnapshot = src.RawSnapshot
	} else if src.RawSnapshot != "" {
		dst.RawSnapshot += " | " + src.RawSnapshot
	}
	if dst.CFDIType == "" {
		dst.CFDIType, dst.RelationType, dst.RelatedUUIDs = src.CFDIType, src.RelationType, src.RelatedUUIDs
	}
	if dst.IssuerRFC == "" {
		dst.IssuerRFC = src.IssuerRFC
	}
	if dst.IssuerName == "" {
		dst.IssuerName = src.IssuerName
	}
	if dst.ReceiverRFC == "" {
		dst.ReceiverRFC = src.ReceiverRFC
	}
	if dst.Folio == "" {
		dst.Folio = src.Folio
	}
	if dst.UUID == "" {
		dst.UUID = src.UUID
	}
	if dst.IssuedAt == "" {
		dst.IssuedAt = src.IssuedAt
	}
	if dst.SubtotalCents == 0 {
		dst.SubtotalCents = src.SubtotalCents
	}
	if dst.TaxCents == 0 {
		dst.TaxCents = src.TaxCents
	}
	if dst.DiscountCents == 0 {
		dst.DiscountCents = src.DiscountCents
	}
	if dst.TotalCents == 0 {
		dst.TotalCents = src.TotalCents
	}
	if dst.PaymentForm == "" {
		dst.PaymentForm = src.PaymentForm
	}
	if dst.PaymentMethod == "" {
		dst.PaymentMethod = src.PaymentMethod
	}
	if dst.CFDIUse == "" {
		dst.CFDIUse = src.CFDIUse
	}
	if dst.IVACents == 0 {
		dst.IVACents = src.IVACents
	}
	if dst.IEPSCents == 0 {
		dst.IEPSCents = src.IEPSCents
	}
	if dst.RetentionISRCents == 0 {
		dst.RetentionISRCents = src.RetentionISRCents
	}
	if dst.RetentionIVACents == 0 {
		dst.RetentionIVACents = src.RetentionIVACents
	}
}
