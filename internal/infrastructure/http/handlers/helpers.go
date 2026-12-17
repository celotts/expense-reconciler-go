package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"

	"expense-reconciler-go/internal/domain/shared"
)

func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func WriteError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	msg := "ocurrió un error inesperado, intenta de nuevo"
	switch {
	case errors.Is(err, shared.ErrNotFound):
		status, msg = http.StatusNotFound, "no se encontró lo que buscabas"
	case errors.Is(err, shared.ErrConflict):
		status, msg = http.StatusConflict, err.Error()
	case errors.Is(err, shared.ErrValidation):
		status, msg = http.StatusUnprocessableEntity, err.Error()
	case errors.Is(err, shared.ErrForbidden):
		status, msg = http.StatusForbidden, "tu rol no tiene permiso para hacer esto"
	case errors.Is(err, shared.ErrUnauthorized):
		status, msg = http.StatusUnauthorized, err.Error()
	default:
		log.Printf("error interno: %v", err)
	}
	WriteJSON(w, status, map[string]string{"error": msg})
}

func Decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if ct := r.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(ct, "application/json") {
		WriteJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "el cuerpo debe venir como JSON (application/json)"})
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "el cuerpo de la petición no es JSON válido"})
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "el cuerpo debe traer un solo objeto JSON"})
		return false
	}
	return true
}
