package handlers

import (
	"net/http"
	"strconv"
	"time"

	apprec "expense-reconciler-go/internal/application/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
)

type BoardHandler struct{ Service apprec.BoardService }

// Board: GET /api/board?year=2026&month=12[&arqueo_cents=433000&funding_id=...]
// Sin year/month usa el mes actual en America/Mexico_City.
// El tenant sale del JWT; funding_id solo elige caja para el arqueo.
func (h BoardHandler) Board(w http.ResponseWriter, r *http.Request) {
	loc, err := time.LoadLocation("America/Mexico_City")
	if err != nil {
		loc = time.UTC
	}
	now := time.Now().In(loc)
	year, month := now.Year(), int(now.Month())
	q := r.URL.Query()
	if v := q.Get("year"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			WriteError(w, shared.Validation("el año del tablero no es válido"))
			return
		}
		year = n
	}
	if v := q.Get("month"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			WriteError(w, shared.Validation("el mes del tablero no es válido"))
			return
		}
		month = n
	}
	var arqueo *int64
	if v := q.Get("arqueo_cents"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			WriteError(w, shared.Validation("el arqueo debe venir en centavos enteros"))
			return
		}
		arqueo = &n
	}
	board, err := h.Service.Board(r.Context(), middleware.ActorFrom(r.Context()),
		year, month, arqueo, q.Get("funding_id"))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, board)
}
