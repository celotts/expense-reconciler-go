package shared

import "strings"

// PageRequest es paginación de servidor: página 1-based, tamaño acotado,
// búsqueda y orden ya validados por el handler (orden por lista blanca).
type PageRequest struct {
	Page     int
	PageSize int
	Query    string
	Sort     string
	Dir      string
}

func (p PageRequest) Normalize() PageRequest {
	if p.Page < 1 {
		p.Page = 1
	}
	if p.PageSize < 1 {
		p.PageSize = 25
	}
	if p.PageSize > 100 {
		p.PageSize = 100
	}
	p.Query = strings.TrimSpace(p.Query)
	if p.Dir != "asc" && p.Dir != "desc" {
		p.Dir = "asc"
	}
	return p
}
func (p PageRequest) Offset() int { p = p.Normalize(); return (p.Page - 1) * p.PageSize }
func TotalPages(total int64, pageSize int) int {
	if pageSize < 1 {
		pageSize = 25
	}
	if total <= 0 {
		return 1
	}
	return int((total + int64(pageSize) - 1) / int64(pageSize))
}
