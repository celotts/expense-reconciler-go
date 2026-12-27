package handlers

import (
	"context"
	"io"
	"net/http"
	"strings"

	apprec "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
)

// Catálogos de onboarding y lista 69-B. Lectura para todos los roles;
// importar/editar solo administrador (la ruta ya lo exige y el servicio
// lo vuelve a exigir para llamadas directas).

type CatalogHandler struct {
	Service apprec.CatalogService
}

type catalogRequest struct {
	Kind   string `json:"kind"`
	Code   string `json:"code"`
	Name   string `json:"name"`
	RFC    string `json:"rfc"`
	Active *bool  `json:"active"`
}

func (h CatalogHandler) List(w http.ResponseWriter, r *http.Request) {
	kind := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("kind")))
	if kind != "" && !rec.ValidCatalogKind(kind) {
		WriteError(w, shared.Validation("el tipo de catálogo debe ser cuenta_contable, categoria, centro_costo o proveedor"))
		return
	}
	onlyActive := r.URL.Query().Get("active") == "1"
	p, paginated, ok := parsePage(w, r, map[string]string{
		"codigo": "", "nombre": "", "actualizado": "", "estado": "",
	}, "nombre", "asc")
	if !ok {
		return
	}
	if paginated {
		type pager interface {
			ListCatalogItemsPage(ctx context.Context, tenantID, kind string, onlyActive bool, p shared.PageRequest) ([]rec.CatalogItem, int64, error)
		}
		if repo, isPager := h.Service.Repo.(pager); isPager {
			items, total, err := repo.ListCatalogItemsPage(r.Context(), middleware.TenantID(r.Context()), kind, onlyActive, p)
			if err != nil {
				WriteError(w, err)
				return
			}
			writePage(w, items, p, total)
			return
		}
	}
	items, err := h.Service.List(r.Context(), middleware.TenantID(r.Context()), kind, onlyActive)
	if err != nil {
		WriteError(w, err)
		return
	}
	if paginated {
		pageItems, total := slicePage(items, p)
		writePage(w, pageItems, p, total)
		return
	}
	WriteJSON(w, http.StatusOK, items)
}

func (h CatalogHandler) Create(w http.ResponseWriter, r *http.Request) {
	var req catalogRequest
	if !Decode(w, r, &req) {
		return
	}
	item := &rec.CatalogItem{Kind: req.Kind, Code: req.Code, Name: req.Name, RFC: req.RFC}
	saved, err := h.Service.Create(r.Context(), middleware.ActorFrom(r.Context()), item)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, saved)
}

func (h CatalogHandler) Update(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req catalogRequest
	if !Decode(w, r, &req) {
		return
	}
	active := true
	if req.Active != nil {
		active = *req.Active
	}
	item := &rec.CatalogItem{ID: id, Kind: req.Kind, Code: req.Code, Name: req.Name, RFC: req.RFC, Active: active}
	saved, err := h.Service.Update(r.Context(), middleware.ActorFrom(r.Context()), item)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, saved)
}

func readUploadCSV(w http.ResponseWriter, r *http.Request, maxBytes int64) ([]byte, string, bool) {
	// Acepta multipart (campo file) o cuerpo CSV directo.
	if strings.Contains(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseMultipartForm(maxBytes); err != nil {
			WriteError(w, shared.Validation("no se pudo leer el archivo subido"))
			return nil, "", false
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			WriteError(w, shared.Validation("falta el archivo CSV (campo file)"))
			return nil, "", false
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
		if err != nil || int64(len(data)) > maxBytes {
			WriteError(w, shared.Validation("el archivo CSV es demasiado grande"))
			return nil, "", false
		}
		return data, header.Filename, true
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes {
		WriteError(w, shared.Validation("el archivo CSV es demasiado grande"))
		return nil, "", false
	}
	return data, "", true
}

func (h CatalogHandler) Import(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	data, _, ok := readUploadCSV(w, r, 2<<20)
	if !ok {
		return
	}
	res, err := h.Service.ImportCSV(r.Context(), middleware.ActorFrom(r.Context()), kind, data)
	if err != nil {
		if res != nil && len(res.Errors) > 0 {
			WriteJSON(w, http.StatusUnprocessableEntity, map[string]any{
				"error":  "el CSV no se importó; corrige los renglones y vuelve a subirlo",
				"errors": res.Errors,
			})
			return
		}
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, res)
}

func (h CatalogHandler) Template(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	csvText, err := apprec.CatalogTemplate(kind)
	if err != nil {
		WriteError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\"plantilla-"+kind+".csv\"")
	_, _ = io.WriteString(w, csvText)
}

func (h CatalogHandler) EFOSStatus(w http.ResponseWriter, r *http.Request) {
	st, err := h.Service.EFOSInfo(r.Context(), middleware.TenantID(r.Context()))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, st)
}

func (h CatalogHandler) EFOSImport(w http.ResponseWriter, r *http.Request) {
	data, filename, ok := readUploadCSV(w, r, 32<<20)
	if !ok {
		return
	}
	source := r.URL.Query().Get("source")
	if source == "" {
		source = filename
	}
	st, err := h.Service.ImportEFOS(r.Context(), middleware.ActorFrom(r.Context()), source, data)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, st)
}

// EFOSRefresh descarga la lista 69-B desde la fuente configurada por el
// operador (EFOS_69B_SOURCE_URL). Sin fuente configurada responde error
// claro: el sistema no inventa ninguna URL ni marca emisores limpios.
func (h CatalogHandler) EFOSRefresh(w http.ResponseWriter, r *http.Request, sourceURL string) {
	if strings.TrimSpace(sourceURL) == "" {
		WriteError(w, shared.Validation("no hay fuente 69-B configurada (EFOS_69B_SOURCE_URL está vacía); importa el archivo oficial que descargaste o pide al operador que configure la fuente que verificó"))
		return
	}
	st, err := h.Service.RefreshEFOSFromURL(r.Context(), middleware.ActorFrom(r.Context()), sourceURL)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, st)
}
