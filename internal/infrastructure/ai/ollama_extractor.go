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
	if o.URL == "" || strings.EqualFold(o.URL, "off") {
		return pending("La lectura con IA está desactivada en la configuración (OLLAMA_URL). Activa Ollama y vuelve a leer."), nil
	}
	ext := strings.ToLower(filepath.Ext(fileName))
	if mime != "image/jpeg" && mime != "image/png" {
		converted, err := ConvertToJPEG(ctx, ext, data)
		if err != nil {
			return pending("No se pudo convertir este formato para leerlo; el original quedó guardado intacto. Detalle: " + err.Error()), nil
		}
		data = converted
	}
	// Copia reducida solo para la IA: la foto completa del iPhone hace
	// lenta la lectura. El original guardado no se toca.
	if reduced, err := reduceForAI(ctx, data); err == nil && len(reduced) > 0 {
		data = reduced
	}
	client := o.Client
	if client == nil {
		client = &http.Client{Timeout: 300 * time.Second}
	}
	prompt := `Lee este comprobante mexicano y responde SOLO JSON con claves: issuer_rfc, issuer_name, folio, issued_at (YYYY-MM-DD), subtotal, tax, discount, total (montos como texto decimal, ej "116.00"), currency, description. El subtotal NO es el precio unitario: es la suma de los renglones antes de impuestos; si hay cantidad, multiplica cantidad por precio unitario. Si el ticket no imprime subtotal ni impuestos por separado, pon subtotal igual al total y tax en 0.00. OJO: en tickets de tienda el TOTAL impreso ya incluye el IVA y al final solo lo desglosa (ej. TOTAL 23.20 y abajo IVA 16% 3.20): en ese caso total es el impreso 23.20, tax es 3.20 y subtotal es total menos tax, 20.00. Nunca sumes el IVA desglosado al total impreso. Si el ticket desglosa varios impuestos (IVA e IEPS), tax es la SUMA de todos. El mensaje AHORRASTE es ahorro ya incluido en los precios: no lo pongas como discount, déjalo solo en la descripción. Si un dato no se ve, déjalo vacío. No inventes datos.`
	body, _ := json.Marshal(map[string]any{
		"model": o.Model, "stream": false, "format": "json", "think": false,
		"keep_alive": "30m",
		"options":    map[string]any{"temperature": 0, "num_ctx": 4096, "num_predict": 400},
		"messages": []map[string]any{{"role": "user", "content": prompt,
			"images": []string{base64.StdEncoding.EncodeToString(data)}}},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.URL+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return o.fallback(ctx, fileName, mime, data)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return pending(fmt.Sprintf("No se pudo conectar con Ollama en %s. Revisa que Ollama esté encendido en la Mac y que el puerto sea el correcto. Detalle: %v", o.URL, err)), nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return pending(fmt.Sprintf("Ollama respondió con error %d usando el modelo %s. Detalle: %s", resp.StatusCode, o.Model, strings.TrimSpace(string(detail)))), nil
	}
	var out struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return o.fallback(ctx, fileName, mime, data)
	}
	var f struct {
		IssuerRFC   string `json:"issuer_rfc"`
		IssuerName  string `json:"issuer_name"`
		Folio       string `json:"folio"`
		IssuedAt    string `json:"issued_at"`
		Subtotal    string `json:"subtotal"`
		Tax         string `json:"tax"`
		Discount    string `json:"discount"`
		Total       string `json:"total"`
		Currency    string `json:"currency"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal([]byte(out.Message.Content), &f); err != nil {
		return pending("Ollama respondió, pero no devolvió datos válidos del ticket. Vuelve a leer o captura los datos."), nil
	}
	if f.Total == "" {
		return pending("Ollama leyó la imagen, pero no encontró el total del ticket. Vuelve a leer o captura los datos."), nil
	}
	parse := func(s string) int64 {
		c, err := shared.ParseDecimal(s)
		if err != nil {
			return 0
		}
		return int64(c)
	}
	subtotal, tax, discount, total := parse(f.Subtotal), parse(f.Tax), parse(f.Discount), parse(f.Total)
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
	cur := f.Currency
	if cur == "" {
		cur = "MXN"
	}
	return &ports.Extracted{
		Kind: kind, IssuerRFC: strings.ToUpper(f.IssuerRFC), IssuerName: f.IssuerName,
		Folio: f.Folio, IssuedAt: f.IssuedAt, SubtotalCents: subtotal,
		TaxCents: tax, DiscountCents: discount, TotalCents: total,
		Currency: cur, Description: f.Description,
		Reason: fmt.Sprintf("Datos leídos con el modelo local %s; verifica antes de conciliar.", o.Model),
	}, nil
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
		attempts = append([][]string{{"pdftoppm", "-jpeg", "-r", "200", "-f", "1", "-l", "1", "-singlefile", in, filepath.Join(dir, "ticket")}}, attempts...)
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

// reduceForAI achica la copia que va al modelo (máx 1400 px, JPEG 80).
func reduceForAI(ctx context.Context, data []byte) ([]byte, error) {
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
	cmd := exec.CommandContext(ctx, "magick", "-limit", "memory", "256MiB", "-limit", "map", "512MiB", "-limit", "disk", "1GiB", "-limit", "area", "64MP", in, "-auto-orient", "-resize", "1400x1400>", "-quality", "80", out)
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return os.ReadFile(out)
}
