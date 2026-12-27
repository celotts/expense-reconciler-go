package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// authoredMsg devuelve el mensaje redactado para el usuario que trae el
// error, o "" si no hay uno seguro. Solo se ecoa lo redactado a propósito:
// el Msg de un AppError, o el texto tras "%w: " al envolver un centinela.
// Nunca se ecoa un error crudo de SQL/red/stack: eso va al log del servidor.
func authoredMsg(err error, sentinel error) string {
	var appErr *shared.AppError
	if errors.As(err, &appErr) && appErr.Msg != "" {
		return safeMsg(appErr.Msg)
	}
	msg := err.Error()
	prefix := sentinel.Error() + ": "
	if strings.HasPrefix(msg, prefix) {
		return safeMsg(strings.TrimPrefix(msg, prefix))
	}
	return ""
}

// safeMsg bloquea mensajes que huelen a detalle interno aunque vengan
// envueltos en un centinela (p. ej. un error de pgx con %w de validación).
func safeMsg(msg string) string {
	if msg == "" || len(msg) > 1000 || strings.ContainsAny(msg, "\n\r") {
		return ""
	}
	low := strings.ToLower(msg)
	for _, marker := range []string{
		"sql", "pgx", "pq:", "select ", "insert into", "update ", "delete from",
		"panic", "goroutine", "dial tcp", "connection refused", "context deadline",
		"/users/", ".go:", "stack trace", "constraint", "duplicate key",
	} {
		if strings.Contains(low, marker) {
			return ""
		}
	}
	return msg
}

func WriteError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	msg := "ocurrió un error inesperado, intenta de nuevo"
	switch {
	case errors.Is(err, rec.ErrDuplicateCFDIUUID):
		status, msg = http.StatusConflict, "ese comprobante tiene el mismo UUID de CFDI que el original ya registrado; dos comprobantes con el mismo UUID no pueden contar a la vez. Déjalo como duplicado o corrige el UUID contra el XML si fue captura errónea"
	case errors.Is(err, shared.ErrNotFound):
		// 404 genérico: no se distingue "no existe" de "es de otra empresa".
		status, msg = http.StatusNotFound, "no se encontró lo que buscabas"
		var appErr *shared.AppError
		if errors.As(err, &appErr) && appErr.Msg != "" {
			if m := safeMsg(appErr.Msg); m != "" {
				msg = m
			}
		}
	case errors.Is(err, shared.ErrConflict):
		status, msg = http.StatusConflict, "esa operación entra en conflicto con el estado actual"
		if m := authoredMsg(err, shared.ErrConflict); m != "" {
			msg = m
		}
	case errors.Is(err, shared.ErrValidation):
		status, msg = http.StatusUnprocessableEntity, "revisa los datos enviados e intenta de nuevo"
		if m := authoredMsg(err, shared.ErrValidation); m != "" {
			msg = m
		}
	case errors.Is(err, shared.ErrForbidden):
		status, msg = http.StatusForbidden, "tu rol no tiene permiso para hacer esto"
		if m := authoredMsg(err, shared.ErrForbidden); m != "" {
			msg = m
		}
	case errors.Is(err, shared.ErrUnauthorized):
		status, msg = http.StatusUnauthorized, "tu sesión no es válida o expiró, inicia sesión de nuevo"
		if m := authoredMsg(err, shared.ErrUnauthorized); m != "" {
			msg = m
		}
	default:
		log.Printf("error interno request_id=%s: %s", shared.SanitizeForLog(w.Header().Get("X-Request-Id")), shared.SanitizeForLog(err.Error()))
	}
	payload := map[string]string{"error": msg}
	if rid := w.Header().Get("X-Request-Id"); rid != "" {
		payload["request_id"] = rid
	}
	WriteJSON(w, status, payload)
}

// Decode lee un solo objeto JSON con límite de 1 MB y campos desconocidos
// rechazados: tenant_id, status, approval_status, extemporaneous y demás
// campos que decide el servidor no se aceptan desde el cliente.
func Decode(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeJSON(w, r, v, false)
}

// DecodeOptional es Decode para cuerpos opcionales (cerrar/reabrir lote,
// enrolar MFA): sin cuerpo es válido, pero un cuerpo presente —también si
// viene chunked, sin Content-Length— se valida igual que en Decode. Antes
// el chequeo ContentLength > 0 dejaba pasar JSON mal formado en chunked.
func DecodeOptional(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.ContentLength == 0 {
		return true
	}
	return decodeJSON(w, r, v, true)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any, optional bool) bool {
	if ct := r.Header.Get("Content-Type"); ct != "" {
		media := strings.ToLower(strings.TrimSpace(strings.Split(ct, ";")[0]))
		if media != "application/json" && !strings.HasSuffix(media, "+json") {
			WriteJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "el cuerpo debe venir como JSON (application/json)"})
			return false
		}
	}
	if r.Body == nil {
		if optional {
			return true
		}
		WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "falta el cuerpo JSON de la petición"})
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var maxErr *http.MaxBytesError
		var typeErr *json.UnmarshalTypeError
		switch {
		case errors.As(err, &maxErr):
			WriteJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "el cuerpo de la petición supera el límite de 1 MB"})
		case errors.Is(err, io.EOF):
			if optional {
				return true
			}
			WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "falta el cuerpo JSON de la petición"})
		case strings.HasPrefix(err.Error(), "json: unknown field "):
			field := strings.Trim(strings.TrimPrefix(err.Error(), "json: unknown field "), "\"")
			if !validIDShape(field) {
				field = "desconocido"
			}
			WriteJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("campo no permitido en la petición: %s; ese dato lo decide el servidor, quítalo e intenta de nuevo", field)})
		case errors.As(err, &typeErr) && typeErr.Field != "":
			WriteJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("el campo %s tiene un tipo incorrecto; revisa el dato e intenta de nuevo", typeErr.Field)})
		default:
			WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "el cuerpo de la petición no es JSON válido"})
		}
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "el cuerpo debe traer un solo objeto JSON"})
		return false
	}
	return true
}

// validIDShape acepta la forma de los ids que emite el servidor (UUID) y
// ids cortos de prueba, y rechaza lo demás antes de que llegue a SQL: un id
// mal formado no debe convertirse en un 500 ni filtrar si existe.
func validIDShape(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

// pathID devuelve el {id} de la ruta si tiene forma válida; si no, responde
// el mismo 404 genérico que un recurso de otra empresa.
func pathID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !validIDShape(id) {
		WriteJSON(w, http.StatusNotFound, map[string]string{"error": "no se encontró lo que buscabas"})
		return "", false
	}
	return id, true
}

// queryIDValido valida un id opcional de query/body (batch_id): vacío es
// válido, con forma inválida es 400 claro sin tocar la base de datos.
func queryIDValido(w http.ResponseWriter, id, campo string) bool {
	if id == "" || validIDShape(id) {
		return true
	}
	WriteJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("el campo %s no tiene un formato válido", campo)})
	return false
}
