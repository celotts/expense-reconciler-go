package handlers

import (
	"net/http"
	"strconv"
	"strings"

	"expense-reconciler-go/internal/domain/shared"
)

// parsePage lee page/page_size/q/sort/dir. Sin page ni page_size devuelve
// paginated=false y el handler conserva la respuesta histórica (arreglo),
// para selectores y cálculos internos. Con página, respuesta en sobre.
func parsePage(w http.ResponseWriter, r *http.Request, sorts map[string]string, defSort, defDir string) (shared.PageRequest, bool, bool) {
	q := r.URL.Query()
	_, hasPage := q["page"]
	_, hasSize := q["page_size"]
	if !hasPage && !hasSize {
		return shared.PageRequest{}, false, true
	}
	p := shared.PageRequest{Page: 1, PageSize: 25, Query: strings.TrimSpace(q.Get("q")), Sort: defSort, Dir: defDir}
	if hasPage {
		n, err := strconv.Atoi(q.Get("page"))
		if err != nil || n < 1 || n > 1000000 {
			WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "la página debe ser un número desde 1"})
			return p, true, false
		}
		p.Page = n
	}
	if hasSize {
		n, err := strconv.Atoi(q.Get("page_size"))
		if err != nil || n < 1 || n > 100 {
			WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "el tamaño de página debe estar entre 1 y 100"})
			return p, true, false
		}
		p.PageSize = n
	}
	if len(p.Query) > 200 {
		WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "la búsqueda es demasiado larga"})
		return p, true, false
	}
	if s := q.Get("sort"); s != "" {
		if _, ok := sorts[s]; !ok {
			WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "orden no permitido"})
			return p, true, false
		}
		p.Sort = s
	}
	if d := strings.ToLower(q.Get("dir")); d != "" {
		if d != "asc" && d != "desc" {
			WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "la dirección debe ser asc o desc"})
			return p, true, false
		}
		p.Dir = d
	}
	return p.Normalize(), true, true
}

func writePage(w http.ResponseWriter, items any, p shared.PageRequest, total int64) {
	WriteJSON(w, http.StatusOK, map[string]any{
		"items": items, "page": p.Page, "page_size": p.PageSize,
		"total": total, "total_pages": shared.TotalPages(total, p.PageSize),
	})
}

// slicePage es respaldo para repos de prueba sin método paginado; el repo
// real pagina en SQL con LIMIT/OFFSET y COUNT.
func slicePage[T any](items []T, p shared.PageRequest) ([]T, int64) {
	total := int64(len(items))
	start := p.Offset()
	if start >= len(items) {
		return []T{}, total
	}
	end := start + p.PageSize
	if end > len(items) {
		end = len(items)
	}
	return items[start:end], total
}
