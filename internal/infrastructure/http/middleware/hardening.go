package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"runtime/debug"
	"strings"
	"time"
)

const (
	// MaxJSONBodyBytes es el límite de los cuerpos JSON de la API.
	MaxJSONBodyBytes = 1 << 20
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
			(r.Method != http.MethodPost && r.Method != http.MethodPut && r.Method != http.MethodPatch) {
			next.ServeHTTP(w, r)
			return
		}
		media := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]))
		if media == "multipart/form-data" {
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

// Recovery convierte un panic de handler en 500 JSON genérico en español;
// el stack queda solo en el log del servidor, nunca en la respuesta.
func Recovery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tw := &trackingWriter{ResponseWriter: w}
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("panic recuperado en %s %s: %v\n%s", r.Method, r.URL.Path, rec, debug.Stack())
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
