package ai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"expense-reconciler-go/internal/application/ports"
	"expense-reconciler-go/internal/domain/shared"
)

// OllamaExtractor optionally asks a local Ollama vision model. Any failure
// falls back to pending manual capture; it never blocks ingestion.
type OllamaExtractor struct {
	URL, Model string
	Fallback   ports.DocumentExtractor
	Client     *http.Client
}

func (o OllamaExtractor) Extract(ctx context.Context, fileName, mime string, data []byte) (*ports.Extracted, error) {
	// PDF de factura: primero el texto embebido (pdftotext + parser
	// determinista). No necesita Ollama y no pierde el total como pasaba
	// al mandarlo como foto de la primera página al modelo de visión.
	var partial *ports.Extracted
	pdf := isPDF(fileName, mime, data)
	if pdf {
		if text, err := extractPDFText(ctx, data); err == nil {
			if parsed, ok := parseInvoiceText(text); ok {
				if !parsed.Pending && parsed.TotalCents > 0 {
					return parsed, nil
				}
				partial = parsed // emisor/folio/fecha aunque falte el total
			}
		}
	}
	if o.URL == "" || strings.EqualFold(o.URL, "off") {
		reason := "La lectura con IA está desactivada en la configuración (OLLAMA_URL). Activa Ollama y vuelve a leer."
		if pdf {
			reason = "El PDF no trae texto embebido útil (parece escaneado) y la lectura con IA está desactivada (OLLAMA_URL). Activa Ollama y vuelve a leer, o captura los datos."
			if partial != nil {
				reason = partial.Reason + " Activa Ollama (OLLAMA_URL) para intentar leerlo como imagen, o captura el total."
			}
		}
		p := pending(reason)
		if pdf {
			p.Kind = "factura"
		}
		mergeExtracted(p, partial)
		return p, nil
	}
	ext := strings.ToLower(filepath.Ext(fileName))
	var images [][]byte
	if pdf {
		// Escaneado: primera página (emisor) y última (totales).
		pages, err := ConvertPDFToJPEGs(ctx, data)
		if err != nil {
			p := pending("No se pudo convertir el PDF a imagen para leerlo; el original quedó guardado intacto. Detalle: " + err.Error())
			p.Kind = "factura"
			mergeExtracted(p, partial)
			return p, nil
		}
		images = pages
	} else {
		if mime != "image/jpeg" && mime != "image/png" {
			converted, err := ConvertToJPEG(ctx, ext, data)
			if err != nil {
				return pending("No se pudo convertir este formato para leerlo; el original quedó guardado intacto. Detalle: " + err.Error()), nil
			}
			data = converted
		}
		images = [][]byte{data}
	}
	// Copia reducida solo para la IA: la foto completa del iPhone hace
	// lenta la lectura. El original guardado no se toca. El PDF se deja
	// más grande: la letra de una factura A4 a 1400 px no se lee.
	maxDim := 1400
	if pdf {
		maxDim = 2200
	}
	for i, img := range images {
		if reduced, err := reduceForAI(ctx, img, maxDim); err == nil && len(reduced) > 0 {
			images[i] = reduced
		}
	}
	f, reason := o.askOllama(ctx, images, pdf)
	if f == nil {
		p := pending(reason)
		if pdf {
			p.Kind = "factura"
		}
		mergeExtracted(p, partial)
		return p, nil
	}
	parse := func(s string) int64 {
		c, err := shared.ParseDecimal(s)
		if err != nil {
			return 0
		}
		return int64(c)
	}
	subtotal, tax, discount, total := parse(string(f.Subtotal)), parse(string(f.Tax)), parse(string(f.Discount)), parse(string(f.Total))
	if total == 0 && subtotal > 0 {
		// El modelo leyó subtotal e impuestos pero no el total: el total
		// es aritmética, no invención.
		total = subtotal + tax - discount
	}
	if tax > 0 && discount == 0 && subtotal == total {
		// IVA incluido desglosado al final: subtotal real = total - IVA.
		subtotal = total - tax
	}
	if tax == 0 && discount > 0 && subtotal == total {
		// Mensaje de ahorro del ticket: el descuento ya viene rebajado en
		// el total impreso, no se resta otra vez. Se conserva como nota.
		f.Description = strings.TrimSpace(f.Description + fmt.Sprintf(" (Ahorro ya incluido en el total: $%.2f)", float64(discount)/100))
		discount = 0
	}
	if discount > 0 {
		if diff := subtotal + tax - total; diff >= -100 && diff <= 100 {
			// AHORRASTE ya incluido: subtotal + impuestos ya da el total
			// impreso (con redondeo); el descuento no se resta otra vez.
			f.Description = strings.TrimSpace(f.Description + fmt.Sprintf(" (Ahorro ya incluido en el total: $%.2f)", float64(discount)/100))
			discount = 0
			tax = total - subtotal
		}
	}
	if diff := subtotal + tax - discount - total; tax > 0 && diff != 0 && diff >= -100 && diff <= 100 {
		// Redondeo de impuestos en tickets de tienda (diferencia <= $1).
		tax -= diff
	}
	if tax == 0 && discount == 0 && total > 0 && subtotal != total {
		// Ticket de tienda sin desglose: el modelo a veces pone el precio
		// unitario como subtotal (2 x 32.50 = 65.00). Sin impuestos ni
		// descuento impresos, el subtotal correcto es el total.
		subtotal = total
	}
	kind := "ticket"
	if pdf {
		kind = "factura"
	}
	cur := strings.ToUpper(strings.TrimSpace(string(f.Currency)))
	if cur == "" {
		cur = "MXN"
	}
	out := &ports.Extracted{
		Kind: kind, IssuerRFC: strings.ToUpper(strings.TrimSpace(string(f.IssuerRFC))), IssuerName: string(f.IssuerName),
		Folio: string(f.Folio), IssuedAt: string(f.IssuedAt), SubtotalCents: subtotal,
		TaxCents: tax, DiscountCents: discount, TotalCents: total,
		Currency: cur, Description: f.Description,
		Reason: fmt.Sprintf("Datos leídos con el modelo local %s; verifica antes de conciliar.", o.Model),
	}
	mergeExtracted(out, partial)
	if out.TotalCents <= 0 {
		out.Pending = true
		out.Reason = fmt.Sprintf("Ollama (%s) leyó el comprobante pero no encontró el total ni subtotal para calcularlo, en dos intentos. Vuelve a leer o captura los datos.", o.Model)
	}
	return out, nil
}

// flexString acepta texto o número: el modelo a veces devuelve los montos
// como número JSON pese al prompt, y eso no debe tumbar toda la lectura.
type flexString string

func (s *flexString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		*s = ""
		return nil
	}
	if b[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*s = flexString(v)
		return nil
	}
	*s = flexString(string(b))
	return nil
}

type ollamaFields struct {
	IssuerRFC   flexString `json:"issuer_rfc"`
	IssuerName  flexString `json:"issuer_name"`
	Folio       flexString `json:"folio"`
	IssuedAt    flexString `json:"issued_at"`
	Subtotal    flexString `json:"subtotal"`
	Tax         flexString `json:"tax"`
	Discount    flexString `json:"discount"`
	Total       flexString `json:"total"`
	Currency    flexString `json:"currency"`
	Description string     `json:"description"`
}

const ollamaPrompt = `Lee este comprobante mexicano y responde SOLO JSON con claves: issuer_rfc, issuer_name, folio, issued_at (YYYY-MM-DD), subtotal, tax, discount, total (montos como texto decimal, ej "116.00"), currency, description. El subtotal NO es el precio unitario: es la suma de los renglones antes de impuestos; si hay cantidad, multiplica cantidad por precio unitario. Si el ticket no imprime subtotal ni impuestos por separado, pon subtotal igual al total y tax en 0.00. OJO: en tickets de tienda el TOTAL impreso ya incluye el IVA y al final solo lo desglosa (ej. TOTAL 23.20 y abajo IVA 16% 3.20): en ese caso total es el impreso 23.20, tax es 3.20 y subtotal es total menos tax, 20.00. Nunca sumes el IVA desglosado al total impreso. Si el ticket desglosa varios impuestos (IVA e IEPS), tax es la SUMA de todos. El mensaje AHORRASTE es ahorro ya incluido en los precios: no lo pongas como discount, déjalo solo en la descripción. Si un dato no se ve, déjalo vacío. No inventes datos.`

// askOllama hace hasta dos intentos: el segundo, solo si el primero no
// trajo total ni subtotal, con instrucción enfocada en el bloque de
// totales. Devuelve nil + motivo preciso si no se pudo.
func (o OllamaExtractor) askOllama(ctx context.Context, images [][]byte, pdf bool) (*ollamaFields, string) {
	client := o.Client
	if client == nil {
		client = &http.Client{Timeout: 300 * time.Second}
	}
	encoded := make([]string, len(images))
	for i, img := range images {
		encoded[i] = base64.StdEncoding.EncodeToString(img)
	}
	prompts := []string{ollamaPrompt}
	retry := ollamaPrompt + ` IMPORTANTE: en el intento anterior no encontraste el total. Busca el bloque de totales al final del documento: las etiquetas TOTAL, TOTAL A PAGAR o IMPORTE TOTAL, junto a SUBTOTAL e IVA. El total es el monto final a pagar, no el precio de un renglón ni el subtotal. Revisa todas las imágenes.`
	if pdf {
		retry += ` Es una factura PDF: la primera imagen trae emisor, RFC, folio y fecha; la última trae subtotal, IVA y total.`
	}
	prompts = append(prompts, retry)
	var lastReason string
	for attempt, prompt := range prompts {
		body, _ := json.Marshal(map[string]any{
			"model": o.Model, "stream": false, "format": "json", "think": false,
			"keep_alive": "30m",
			"options":    map[string]any{"temperature": 0, "num_ctx": 8192, "num_predict": 600},
			"messages": []map[string]any{{"role": "user", "content": prompt,
				"images": encoded}},
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.URL+"/api/chat", bytes.NewReader(body))
		if err != nil {
			return nil, "La dirección de Ollama (OLLAMA_URL) no es válida; revisa la configuración."
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Sprintf("No se pudo conectar con Ollama en %s. Revisa que Ollama esté encendido en la Mac y que el puerto sea el correcto. Detalle: %v", o.URL, err)
		}
		if resp.StatusCode != http.StatusOK {
			detail, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
			resp.Body.Close()
			return nil, fmt.Sprintf("Ollama respondió con error %d usando el modelo %s. Revisa que el modelo exista (ollama list) y sea de visión. Detalle: %s", resp.StatusCode, o.Model, strings.TrimSpace(string(detail)))
		}
		var out struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		}
		decErr := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out)
		resp.Body.Close()
		if decErr != nil {
			lastReason = fmt.Sprintf("Ollama (%s) respondió algo que no se pudo interpretar como JSON.", o.Model)
			continue
		}
		var f ollamaFields
		if err := json.Unmarshal([]byte(extractJSONObject(out.Message.Content)), &f); err != nil {
			lastReason = fmt.Sprintf("Ollama (%s) respondió, pero no devolvió datos válidos del comprobante.", o.Model)
			continue
		}
		total, _ := shared.ParseDecimal(strings.TrimSpace(string(f.Total)))
		subtotal, _ := shared.ParseDecimal(strings.TrimSpace(string(f.Subtotal)))
		if total > 0 || subtotal > 0 {
			return &f, ""
		}
		lastReason = fmt.Sprintf("Ollama (%s) leyó el comprobante pero no encontró el total ni el subtotal (intento %d de %d).", o.Model, attempt+1, len(prompts))
		if attempt == len(prompts)-1 {
			// Conserva lo que sí leyó (emisor, folio, fecha) aunque falte
			// el total: el llamador lo marca pendiente con motivo preciso.
			return &f, lastReason
		}
	}
	return nil, lastReason + " Vuelve a leer o captura los datos."
}

// extractJSONObject rescata el primer objeto JSON si el modelo lo envuelve
// en texto o en un bloque de código.
func extractJSONObject(s string) string {
	s = strings.TrimSpace(s)
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start >= 0 && end > start {
		return s[start : end+1]
	}
	return s
}
func pending(reason string) *ports.Extracted {
	return &ports.Extracted{Kind: "ticket", Currency: "MXN", Pending: true, Reason: reason}
}
func (o OllamaExtractor) fallback(ctx context.Context, fn, mime string, data []byte) (*ports.Extracted, error) {
	if o.Fallback != nil {
		return o.Fallback.Extract(ctx, fn, mime, data)
	}
	return MockExtractor{}.Extract(ctx, fn, mime, data)
}

func ConvertToJPEG(ctx context.Context, ext string, data []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	switch ext {
	case ".heic", ".heif", ".avif", ".pdf", ".webp", ".tif", ".tiff", ".bmp", ".gif", ".jpg", ".jpeg", ".png":
	default:
		ext = ".img"
	}
	dir, err := os.MkdirTemp("", "heic-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if ext == "" {
		ext = ".img"
	}
	in := filepath.Join(dir, "ticket"+ext)
	out := filepath.Join(dir, "ticket.jpg")
	if err := os.WriteFile(in, data, 0600); err != nil {
		return nil, err
	}
	attempts := [][]string{
		{"magick", "-limit", "memory", "256MiB", "-limit", "map", "512MiB", "-limit", "disk", "1GiB", "-limit", "area", "64MP", in + "[0]", "-auto-orient", "-quality", "90", out},
		{"ffmpeg", "-y", "-i", in, "-frames:v", "1", "-q:v", "2", out},
	}
	if ext == ".heic" || ext == ".heif" || ext == ".avif" {
		attempts = append([][]string{{"heif-convert", "-q", "90", in, out}}, attempts...)
	}
	if ext == ".pdf" {
		attempts = append([][]string{{"pdftoppm", "-jpeg", "-r", "300", "-f", "1", "-l", "1", "-singlefile", in, filepath.Join(dir, "ticket")}}, attempts...)
	}
	var lastErr error
	for _, args := range attempts {
		_ = os.Remove(out)
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		output, err := cmd.CombinedOutput()
		if err == nil {
			if converted, readErr := os.ReadFile(out); readErr == nil && len(converted) > 0 {
				return converted, nil
			}
		}
		detail := strings.TrimSpace(string(output))
		if lines := strings.Split(detail, "\n"); len(lines) > 0 {
			detail = strings.TrimSpace(lines[len(lines)-1])
		}
		if len(detail) > 220 {
			detail = detail[:220] + "…"
		}
		lastErr = fmt.Errorf("%s: %v: %s", args[0], err, detail)
	}
	return nil, lastErr
}

// ConvertPDFToJPEGs rinde la primera página y, si hay más, también la
// última (ahí va el bloque de totales) a 300 dpi. Solo se usa cuando el
// PDF no trae texto embebido útil.
func ConvertPDFToJPEGs(ctx context.Context, data []byte) ([][]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "pdfimg-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	in := filepath.Join(dir, "comprobante.pdf")
	if err := os.WriteFile(in, data, 0o600); err != nil {
		return nil, err
	}
	pages := 1
	if out, err := exec.CommandContext(ctx, "pdfinfo", in).Output(); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			if strings.HasPrefix(line, "Pages:") {
				fmt.Sscanf(strings.TrimSpace(strings.TrimPrefix(line, "Pages:")), "%d", &pages)
			}
		}
	}
	if pages < 1 {
		pages = 1
	}
	if pages > 50 {
		pages = 50
	}
	want := []int{1}
	if pages > 1 {
		want = append(want, pages)
	}
	var images [][]byte
	for _, page := range want {
		prefix := filepath.Join(dir, fmt.Sprintf("pagina-%d", page))
		cmd := exec.CommandContext(ctx, "pdftoppm", "-jpeg", "-r", "300",
			"-f", fmt.Sprint(page), "-l", fmt.Sprint(page), "-singlefile", in, prefix)
		output, err := cmd.CombinedOutput()
		if err != nil {
			detail := strings.TrimSpace(string(output))
			if len(detail) > 220 {
				detail = detail[:220] + "…"
			}
			return nil, fmt.Errorf("pdftoppm página %d: %v: %s", page, err, detail)
		}
		img, err := os.ReadFile(prefix + ".jpg")
		if err != nil || len(img) == 0 {
			return nil, fmt.Errorf("pdftoppm página %d no generó imagen", page)
		}
		images = append(images, img)
	}
	return images, nil
}

// reduceForAI achica la copia que va al modelo (máx maxDim px, JPEG 85).
func reduceForAI(ctx context.Context, data []byte, maxDim int) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "ai-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	in := filepath.Join(dir, "in.img")
	out := filepath.Join(dir, "out.jpg")
	if err := os.WriteFile(in, data, 0o600); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "magick", "-limit", "memory", "256MiB", "-limit", "map", "512MiB", "-limit", "disk", "1GiB", "-limit", "area", "64MP", in, "-auto-orient", "-resize", fmt.Sprintf("%dx%d>", maxDim, maxDim), "-quality", "85", out)
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return os.ReadFile(out)
}
