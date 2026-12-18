package middleware

import (
	"encoding/json"
	"log"
	"net/http"
	"runtime/debug"
)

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
