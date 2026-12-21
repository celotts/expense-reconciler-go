package shared

import "errors"

var (
	ErrNotFound     = errors.New("no encontrado")
	ErrConflict     = errors.New("conflicto")
	ErrValidation   = errors.New("datos inválidos")
	ErrForbidden    = errors.New("sin permiso")
	ErrUnauthorized = errors.New("no autorizado")
)

type AppError struct {
	Kind error
	Msg  string
}

func (e *AppError) Error() string { return e.Msg }
func (e *AppError) Unwrap() error { return e.Kind }
func Validation(msg string) error { return &AppError{ErrValidation, msg} }
func Conflict(msg string) error   { return &AppError{ErrConflict, msg} }
func NotFound(msg string) error   { return &AppError{ErrNotFound, msg} }
func Forbidden(msg string) error  { return &AppError{ErrForbidden, msg} }
