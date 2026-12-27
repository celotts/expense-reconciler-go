package middleware

import (
	"bytes"
	"fmt"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"runtime/debug"
	"strings"
	"time"

	"expense-reconciler-go/internal/domain/shared"
)

const (
	// MaxJSONBodyBytes es el límite de los cuerpos JSON de la API.
	MaxJSONBodyBytes = 1 << 20
	// MaxMultipartBodyBytes es el tope global de subidas (lote de tickets
	// o estado de cuenta). Los handlers conservan límites por archivo;
	// esto evita un chunked sin fin antes de auth/handler (DoS de disco/
	// memoria y parsers XML/PDF/IA con entradas enormes: XXE/billion
	// laughs quedan acotados en tamaño, el parser sigue siendo del handler).
	MaxMultipartBodyBytes  = 128 << 20
	maxMultipartDrainBytes = 8 << 20
	// Drenar un poco más que el límite permite entregar el 413 sin que el
	// servidor cierre el socket mientras el cliente todavía sube el cuerpo
	// (eso convertía la respuesta en un URLError/reset para el cliente).
	// El tope evita convertir el drenado en una vía de DoS sin límite.
	maxJSONDrainBytes = 2 << 20
)

// JSONBodyLimit rechaza cuerpos no-multipart mayores a 1 MiB antes de auth:
// si auth rechazaba primero sin leer el cuerpo, Go cerraba la conexión con
// ~1 MiB sin drenar y el cliente no recibía ni el 401 ni el 413. Las subidas
// multipart (tickets/estados) conservan sus límites propios en handlers.
func JSONBodyLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil || !strings.HasPrefix(r.URL.Path, "/api/") ||
			(r.Method != http.MethodPost && r.Method != http.MethodPut && r.Method != http.MethodPatch && r.Method != http.MethodDelete) {
			next.ServeHTTP(w, r)
			return
		}
		media := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]))
		if media == "multipart/form-data" {
			if r.ContentLength > MaxMultipartBodyBytes {
				drainRequestBody(w, r, maxMultipartDrainBytes)
				w.Header().Set("Connection", "close")
				writeJSONError(w, http.StatusRequestEntityTooLarge, "la subida supera el límite total de 128 MB; sube el lote en partes")
				return
			}
			// Chunked o declarado menor: el lector corta al pasar el tope
			// aunque el cliente mienta en Content-Length.
			r.Body = http.MaxBytesReader(w, r.Body, MaxMultipartBodyBytes)
			next.ServeHTTP(w, r)
			return
		}
		if r.ContentLength > MaxJSONBodyBytes {
			drainRequestBody(w, r, maxJSONDrainBytes)
			if r.ContentLength > maxJSONDrainBytes {
				w.Header().Set("Connection", "close")
			}
			writeJSONError(w, http.StatusRequestEntityTooLarge, "el cuerpo de la petición supera el límite de 1 MB")
			return
		}
		if r.ContentLength < 0 {
			// Chunked: sin longitud declarada hay que leer con tope antes de
			// auth para no cerrar con el cuerpo sin drenar.
			body, err := io.ReadAll(io.LimitReader(r.Body, MaxJSONBodyBytes+1))
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "no se pudo leer el cuerpo de la petición")
				return
			}
			if len(body) > MaxJSONBodyBytes {
				drainRequestBody(w, r, maxJSONDrainBytes-MaxJSONBodyBytes)
				writeJSONError(w, http.StatusRequestEntityTooLarge, "el cuerpo de la petición supera el límite de 1 MB")
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			r.ContentLength = int64(len(body))
		}
		next.ServeHTTP(w, r)
	})
}

func drainRequestBody(w http.ResponseWriter, r *http.Request, max int64) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(10 * time.Second))
	_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, max))
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// trackingWriter recuerda si ya se escribió la respuesta y puede suprimir
// el cuerpo cuando MethodNotAllowedJSON ya respondió en JSON.
type trackingWriter struct {
	http.ResponseWriter
	wrote      bool
	suppressed bool
}

func (t *trackingWriter) WriteHeader(status int) {
	if t.wrote {
		return
	}
	t.wrote = true
	if status == http.StatusMethodNotAllowed {
		// El ServeMux responde 405 en texto plano en inglés; la API siempre
		// responde JSON en español. El header Allow del mux se conserva.
		t.suppressed = true
		t.Header().Set("Content-Type", "application/json; charset=utf-8")
		t.ResponseWriter.WriteHeader(status)
		_ = json.NewEncoder(t.ResponseWriter).Encode(map[string]string{"error": "método no permitido para esta ruta"})
		return
	}
	t.ResponseWriter.WriteHeader(status)
}

func (t *trackingWriter) Write(b []byte) (int, error) {
	if t.suppressed {
		return len(b), nil
	}
	if !t.wrote {
		t.WriteHeader(http.StatusOK)
	}
	return t.ResponseWriter.Write(b)
}

// Unwrap deja que http.ResponseController llegue al writer real.
func (t *trackingWriter) Unwrap() http.ResponseWriter { return t.ResponseWriter }

// MethodNotAllowedJSON convierte el 405 de texto plano del ServeMux en el
// JSON en español de la API, sin tocar ninguna otra respuesta.
func MethodNotAllowedJSON(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&trackingWriter{ResponseWriter: w}, r)
	})
}

// SameOriginGuard: defensa CSRF en profundidad para toda mutación /api.
// La API usa Bearer (no cookie) salvo refresh/logout, que ya exigen doble
// envío; aun así, si el navegador manda Origin/Referer de otro host o
// Sec-Fetch-Site=cross-site, se rechaza. Sin Origin (Postman/curl) pasa:
// ahí no hay cookie que un sitio ajeno pueda abusar. Con TrustProxy el
// host esperado puede venir de X-Forwarded-Host (proxy propio que lo
// sobrescribe); sin TrustProxy ese header se ignora.
func SameOriginGuard(next http.Handler, trustProxy bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mutating := r.Method == http.MethodPost || r.Method == http.MethodPut ||
			r.Method == http.MethodPatch || r.Method == http.MethodDelete
		if !mutating || !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
			writeJSONError(w, http.StatusForbidden, "la petición viene de otro sitio y fue rechazada; recarga la página e intenta de nuevo")
			return
		}
		expected := r.Host
		if trustProxy {
			if fh := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0]); fh != "" && len(fh) <= 255 {
				expected = fh
			}
		}
		// Todos los que vengan deben ser del mismo host: un Origin bueno
		// no tapa un Referer ajeno.
		for _, raw := range []string{r.Header.Get("Origin"), r.Header.Get("Referer")} {
			if raw == "" {
				continue
			}
			u, err := url.Parse(raw)
			if err != nil || u.Host == "" || !strings.EqualFold(u.Host, expected) {
				writeJSONError(w, http.StatusForbidden, "la petición viene de otro sitio y fue rechazada; recarga la página e intenta de nuevo")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// ConcurrencyLimit acota operaciones caras simultáneas (subida+IA,
// importación, reproceso): sin esto, N subidas paralelas saturan CPU/
// memoria aunque cada una respete su tamaño. No encola: responde 429
// claro para reintentar, en vez de acumular trabajo hasta colapsar.
func ConcurrencyLimit(next http.Handler, max int) http.Handler {
	if max <= 0 {
		max = 3
	}
	sem := make(chan struct{}, max)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
			next.ServeHTTP(w, r)
		default:
			w.Header().Set("Retry-After", "30")
			writeJSONError(w, http.StatusTooManyRequests, "hay varias lecturas en curso; espera unos segundos e intenta de nuevo")
		}
	})
}

// Recovery convierte un panic de handler en 500 JSON genérico en español;
// el stack queda solo en el log del servidor, nunca en la respuesta.
func Recovery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tw := &trackingWriter{ResponseWriter: w}
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("panic recuperado en %s %s: %s\n%s", shared.SanitizeForLog(r.Method), shared.SanitizeForLog(r.URL.Path), shared.SanitizeForLog(fmt.Sprint(rec)), debug.Stack())
				if !tw.wrote {
					tw.Header().Set("Content-Type", "application/json; charset=utf-8")
					tw.ResponseWriter.WriteHeader(http.StatusInternalServerError)
					_ = json.NewEncoder(tw.ResponseWriter).Encode(map[string]string{"error": "ocurrió un error inesperado, intenta de nuevo"})
				}
			}
		}()
		next.ServeHTTP(tw, r)
	})
}
