package handlers

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"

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
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(v); err != nil {
		WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "el cuerpo de la petición no es JSON válido"})
		return false
	}
	return true
}
