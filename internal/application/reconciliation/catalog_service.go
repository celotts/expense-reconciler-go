package reconciliation

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/infrastructure/outbound"
	"expense-reconciler-go/internal/infrastructure/security"
)

// Catálogos de onboarding + lista 69-B/EFOS. Solo el administrador
// importa/edita catálogos y la lista 69-B (configuración de la empresa);
// todos los roles pueden consultarlos. Nada se inventa: sin lista 69-B
// importada y vigente, el estado es sin_verificar, nunca "limpio".

type CatalogRepo interface {
	ListCatalogItems(ctx context.Context, tenantID, kind string, onlyActive bool) ([]rec.CatalogItem, error)
	UpsertCatalogItems(ctx context.Context, tenantID, actorID string, items []rec.CatalogItem) (created, updated int, err error)
	UpdateCatalogItem(ctx context.Context, tenantID string, item *rec.CatalogItem) error
	ReplaceEFOSList(ctx context.Context, tenantID, actorID, sourceName, sourceSHA string, entries map[string]string) error
	EFOSLookup(ctx context.Context, tenantID, rfc string) (situacion string, importedAt *time.Time, count int, err error)
	EFOSMeta(ctx context.Context, tenantID string) (sourceName, sourceSHA string, count int, importedAt *time.Time, err error)
}

type CatalogService struct {
	Repo  CatalogRepo
	Audit AuditFunc
	// EFOSRequired: si la empresa/operador lo exige (EFOS_69B_REQUIRED),
	// un CFDI sin revisión 69-B limpia y vigente no es deducible.
	EFOSRequired bool
	// EFOSMaxAgeDays: antigüedad máxima de la lista importada para
	// considerarla vigente (0 = 35 días por defecto).
	EFOSMaxAgeDays int
}

func (s CatalogService) audit(ctx context.Context, a Actor, action, summary string) {
	if s.Audit != nil {
		s.Audit(ctx, a.TenantID, a.ID, a.Name, action, summary)
	}
}

func requireCatalogAdmin(a Actor) error {
	if a.Role != "admin" {
		return shared.Forbidden("solo el administrador importa y edita los catálogos y la lista 69-B de la empresa")
	}
	return nil
}

func (s CatalogService) List(ctx context.Context, tenantID, kind string, onlyActive bool) ([]rec.CatalogItem, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != "" && !rec.ValidCatalogKind(kind) {
		return nil, shared.Validation("el tipo de catálogo debe ser cuenta_contable, categoria, centro_costo o proveedor")
	}
	items, err := s.Repo.ListCatalogItems(ctx, tenantID, kind, onlyActive)
	if items == nil {
		items = []rec.CatalogItem{}
	}
	return items, err
}

func (s CatalogService) Create(ctx context.Context, a Actor, item *rec.CatalogItem) (*rec.CatalogItem, error) {
	if err := requireCatalogAdmin(a); err != nil {
		return nil, err
	}
	item.TenantID = a.TenantID
	item.Active = true
	if reason := rec.ValidateCatalogItem(item); reason != "" {
		return nil, shared.Validation(reason)
	}
	if item.ID == "" {
		item.ID = security.NewID()
	}
	created, _, err := s.Repo.UpsertCatalogItems(ctx, a.TenantID, a.ID, []rec.CatalogItem{*item})
	if err != nil {
		return nil, err
	}
	_ = created
	s.audit(ctx, a, "catalogo_guardado", fmt.Sprintf("%s guardó %s %s (%s) en el catálogo de %s.", a.Name, item.Code, item.Name, item.Kind, rec.CatalogKindLabel(item.Kind)))
	items, err := s.Repo.ListCatalogItems(ctx, a.TenantID, item.Kind, false)
	if err != nil {
		return item, nil
	}
	for i := range items {
		if strings.EqualFold(items[i].Code, item.Code) {
			return &items[i], nil
		}
	}
	return item, nil
}

func (s CatalogService) Update(ctx context.Context, a Actor, item *rec.CatalogItem) (*rec.CatalogItem, error) {
	if err := requireCatalogAdmin(a); err != nil {
		return nil, err
	}
	item.TenantID = a.TenantID
	if reason := rec.ValidateCatalogItem(item); reason != "" {
		return nil, shared.Validation(reason)
	}
	if err := s.Repo.UpdateCatalogItem(ctx, a.TenantID, item); err != nil {
		return nil, err
	}
	estado := "activo"
	if !item.Active {
		estado = "desactivado (no se borra el historial)"
	}
	s.audit(ctx, a, "catalogo_editado", fmt.Sprintf("%s dejó %s %s (%s) en estado %s.", a.Name, item.Code, item.Name, item.Kind, estado))
	return item, nil
}

type CatalogImportResult struct {
	Kind    string   `json:"kind"`
	Created int      `json:"created"`
	Updated int      `json:"updated"`
	Total   int      `json:"total"`
	Errors  []string `json:"errors,omitempty"`
}

// ParseCatalogCSV lee el CSV de un catálogo. Encabezados aceptados
// (sin acentos/mayúsculas): codigo, nombre y rfc opcional; para
// proveedores basta rfc,nombre. Todo o nada: un renglón malo rechaza el
// archivo completo con el número de línea, no se importa a medias.
func ParseCatalogCSV(kind string, data []byte) ([]rec.CatalogItem, []string) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if !rec.ValidCatalogKind(kind) {
		return nil, []string{"el tipo de catálogo debe ser cuenta_contable, categoria, centro_costo o proveedor"}
	}
	if len(data) == 0 {
		return nil, []string{"el archivo CSV está vacío"}
	}
	if len(data) > 2<<20 {
		return nil, []string{"el archivo CSV supera 2 MB; divídelo en partes"}
	}
	text := strings.TrimPrefix(string(data), "\ufeff")
	r := csv.NewReader(strings.NewReader(text))
	r.TrimLeadingSpace = true
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil {
		return nil, []string{"no se pudo leer el CSV: " + err.Error()}
	}
	if len(rows) < 2 {
		return nil, []string{"el CSV necesita encabezado y al menos un renglón"}
	}
	if len(rows)-1 > 5000 {
		return nil, []string{"el CSV trae más de 5,000 renglones; divídelo en partes"}
	}
	header := map[string]int{}
	for i, h := range rows[0] {
		header[normalizeHeader(h)] = i
	}
	codeIdx, hasCode := header["codigo"]
	if !hasCode {
		codeIdx, hasCode = header["clave"]
	}
	rfcIdx, hasRFC := header["rfc"]
	nameIdx, hasName := header["nombre"]
	if !hasName {
		nameIdx, hasName = header["descripcion"]
	}
	if !hasName || (!hasCode && !hasRFC) {
		return nil, []string{"el encabezado debe traer codigo,nombre (proveedores: rfc,nombre)"}
	}
	get := func(row []string, idx int, ok bool) string {
		if !ok || idx >= len(row) {
			return ""
		}
		return strings.TrimSpace(row[idx])
	}
	var items []rec.CatalogItem
	var errs []string
	seen := map[string]int{}
	for i, row := range rows[1:] {
		line := i + 2
		if len(row) == 1 && strings.TrimSpace(row[0]) == "" {
			continue
		}
		it := rec.CatalogItem{
			Kind: kind,
			Code: get(row, codeIdx, hasCode),
			Name: get(row, nameIdx, hasName),
			RFC:  get(row, rfcIdx, hasRFC),
		}
		if reason := rec.ValidateCatalogItem(&it); reason != "" {
			errs = append(errs, fmt.Sprintf("línea %d: %s", line, reason))
			continue
		}
		key := strings.ToLower(it.Code)
		if prev, dup := seen[key]; dup {
			errs = append(errs, fmt.Sprintf("línea %d: código %s repetido (ya viene en la línea %d)", line, it.Code, prev))
			continue
		}
		seen[key] = line
		items = append(items, it)
	}
	if len(errs) > 0 {
		return nil, errs
	}
	if len(items) == 0 {
		return nil, []string{"el CSV no trae renglones válidos"}
	}
	return items, nil
}

func (s CatalogService) ImportCSV(ctx context.Context, a Actor, kind string, data []byte) (*CatalogImportResult, error) {
	if err := requireCatalogAdmin(a); err != nil {
		return nil, err
	}
	items, errs := ParseCatalogCSV(kind, data)
	if len(errs) > 0 {
		return &CatalogImportResult{Kind: kind, Errors: errs},
			shared.Validation("el CSV no se importó: " + strings.Join(errs, "; "))
	}
	for i := range items {
		items[i].ID = security.NewID()
		items[i].TenantID = a.TenantID
		items[i].Active = true
	}
	created, updated, err := s.Repo.UpsertCatalogItems(ctx, a.TenantID, a.ID, items)
	if err != nil {
		return nil, err
	}
	s.audit(ctx, a, "catalogo_importado", fmt.Sprintf("%s importó el catálogo de %s: %d nuevo(s), %d actualizado(s), %d en total. Reimportar el mismo archivo no duplica.", a.Name, rec.CatalogKindLabel(kind), created, updated, len(items)))
	return &CatalogImportResult{Kind: kind, Created: created, Updated: updated, Total: len(items)}, nil
}

// CatalogTemplate devuelve el CSV plantilla de un catálogo (encabezado +
// un ejemplo marcado como ejemplo, para borrar antes de importar).
func CatalogTemplate(kind string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case rec.CatalogProveedor:
		return "rfc,nombre\nXAXX010101000,EJEMPLO borrar esta línea\n", nil
	case rec.CatalogCuentaContable:
		return "codigo,nombre\n601-01,EJEMPLO borrar esta línea\n", nil
	case rec.CatalogCategoria:
		return "codigo,nombre\ncombustible,EJEMPLO borrar esta línea\n", nil
	case rec.CatalogCentroCosto:
		return "codigo,nombre\nadministracion,EJEMPLO borrar esta línea\n", nil
	}
	return "", shared.Validation("el tipo de catálogo debe ser cuenta_contable, categoria, centro_costo o proveedor")
}

// ---- Lista 69-B / EFOS ----

type EFOSStatus struct {
	Configured   bool       `json:"configured"`
	Required     bool       `json:"required"`
	SourceName   string     `json:"source_name,omitempty"`
	SourceSHA256 string     `json:"source_sha256,omitempty"`
	EntriesCount int        `json:"entries_count"`
	ImportedAt   *time.Time `json:"imported_at,omitempty"`
	Stale        bool       `json:"stale"`
	Message      string     `json:"message"`
}

func (s CatalogService) maxAge() time.Duration {
	days := s.EFOSMaxAgeDays
	if days <= 0 {
		days = 35
	}
	return time.Duration(days) * 24 * time.Hour
}

func (s CatalogService) EFOSInfo(ctx context.Context, tenantID string) (*EFOSStatus, error) {
	name, sha, count, importedAt, err := s.Repo.EFOSMeta(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	st := &EFOSStatus{Required: s.EFOSRequired, SourceName: name, SourceSHA256: sha, EntriesCount: count, ImportedAt: importedAt}
	if importedAt == nil {
		st.Message = "Sin lista 69-B importada: ningún emisor se marca limpio; los CFDI quedan sin verificar en 69-B hasta que el administrador importe la lista oficial que descargó."
		if s.EFOSRequired {
			st.Message += " Como la revisión 69-B es obligatoria en esta instalación, sin lista vigente el CFDI no es deducible."
		}
		return st, nil
	}
	st.Configured = true
	st.Stale = time.Since(*importedAt) > s.maxAge()
	if st.Stale {
		st.Message = "La lista 69-B importada ya venció su vigencia de revisión; impórtala de nuevo. Mientras tanto ningún emisor se marca limpio."
	} else {
		st.Message = "Lista 69-B importada y vigente para revisar emisores."
	}
	return st, nil
}

// ParseEFOSCSV lee la lista 69-B que el administrador descargó de la
// fuente oficial. No se asume un formato único inventado: se buscan las
// columnas RFC y Situación (con o sin acentos) en el encabezado; si no
// están, se rechaza. Situaciones aceptadas: presunto, definitivo,
// desvirtuado, sentencia favorable. Todo o nada.
func ParseEFOSCSV(data []byte) (map[string]string, []string) {
	if len(data) == 0 {
		return nil, []string{"el archivo de la lista 69-B está vacío"}
	}
	if len(data) > 32<<20 {
		return nil, []string{"el archivo de la lista 69-B supera 32 MB"}
	}
	text := strings.TrimPrefix(string(data), "\ufeff")
	r := csv.NewReader(strings.NewReader(text))
	r.TrimLeadingSpace = true
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	entries := map[string]string{}
	var errs []string
	rfcIdx, sitIdx := -1, -1
	line := 0
	for {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		line++
		if err != nil {
			return nil, []string{fmt.Sprintf("línea %d: no se pudo leer el CSV", line)}
		}
		if rfcIdx < 0 || sitIdx < 0 {
			foundRFC, foundSit := -1, -1
			for i, h := range row {
				switch normalizeHeader(h) {
				case "rfc":
					foundRFC = i
				case "situacion", "situaciondelcontribuyente", "estado":
					foundSit = i
				}
			}
			if foundRFC >= 0 && foundSit >= 0 {
				rfcIdx, sitIdx = foundRFC, foundSit
				continue
			}
			if line > 5 {
				return nil, []string{"no se encontraron las columnas RFC y Situación en el encabezado de la lista 69-B; descarga el archivo oficial en CSV y vuelve a intentarlo"}
			}
			continue
		}
		if rfcIdx < 0 || sitIdx < 0 || len(row) <= rfcIdx || len(row) <= sitIdx {
			continue
		}
		rfc := rec.NormalizeRFC(row[rfcIdx])
		if rfc == "" {
			continue
		}
		if !rec.ValidRFC(rfc) {
			errs = append(errs, fmt.Sprintf("línea %d: RFC con formato inválido", line))
			if len(errs) >= 20 {
				return nil, errs
			}
			continue
		}
		situacion := normalizeHeader(row[sitIdx])
		switch situacion {
		case "presunto", "definitivo", "desvirtuado":
			// se conserva
		case "sentenciafavorable":
			situacion = "sentencia_favorable"
		default:
			errs = append(errs, fmt.Sprintf("línea %d: situación 69-B no reconocida (%q)", line, strings.TrimSpace(row[sitIdx])))
			if len(errs) >= 20 {
				return nil, errs
			}
			continue
		}
		// Si un RFC aparece varias veces manda la situación más grave.
		if prev, ok := entries[rfc]; !ok || efosSeverity(situacion) > efosSeverity(prev) {
			entries[rfc] = situacion
		}
	}
	if rfcIdx < 0 || sitIdx < 0 {
		return nil, []string{"no se encontraron las columnas RFC y Situación en el encabezado de la lista 69-B"}
	}
	if len(errs) > 0 {
		return nil, errs
	}
	if len(entries) == 0 {
		return nil, []string{"la lista 69-B no trae renglones; no se reemplaza la lista anterior con una vacía"}
	}
	return entries, nil
}

func efosSeverity(s string) int {
	switch s {
	case "definitivo":
		return 3
	case "presunto":
		return 2
	case "desvirtuado", "sentencia_favorable":
		return 1
	}
	return 0
}

func (s CatalogService) ImportEFOS(ctx context.Context, a Actor, sourceName string, data []byte) (*EFOSStatus, error) {
	if err := requireCatalogAdmin(a); err != nil {
		return nil, err
	}
	entries, errs := ParseEFOSCSV(data)
	if len(errs) > 0 {
		return nil, shared.Validation("la lista 69-B no se importó (se conserva la anterior): " + strings.Join(errs, "; "))
	}
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	if strings.TrimSpace(sourceName) == "" {
		sourceName = "archivo importado por el administrador"
	}
	if err := s.Repo.ReplaceEFOSList(ctx, a.TenantID, a.ID, strings.TrimSpace(sourceName), sha, entries); err != nil {
		return nil, err
	}
	s.audit(ctx, a, "efos_69b_importada", fmt.Sprintf("%s importó la lista 69-B (%s): %d RFC, SHA-256 %s. Los emisores se revisan contra esta lista; sin lista vigente ninguno se marca limpio.", a.Name, sourceName, len(entries), sha))
	return s.EFOSInfo(ctx, a.TenantID)
}

// CheckEFOS revisa el RFC emisor contra la lista importada. Fail-closed:
// sin lista, lista vencida o error de lectura = sin_verificar (nunca
// no_listado). Desvirtuado/sentencia favorable = no_listado (ya no está
// en el supuesto), con el mensaje que lo explica.
func (s CatalogService) CheckEFOS(ctx context.Context, tenantID, issuerRFC string) (status, message string) {
	issuerRFC = rec.NormalizeRFC(issuerRFC)
	if issuerRFC == "" || s.Repo == nil {
		return rec.EFOSSinVerificar, "Sin RFC emisor no se puede revisar la lista 69-B."
	}
	situacion, importedAt, _, err := s.Repo.EFOSLookup(ctx, tenantID, issuerRFC)
	if err != nil {
		return rec.EFOSSinVerificar, "No se pudo leer la lista 69-B importada; el emisor queda sin verificar, no limpio."
	}
	if importedAt == nil {
		return rec.EFOSSinVerificar, "Sin lista 69-B importada en la empresa: el emisor no se marca limpio hasta que el administrador importe la lista oficial."
	}
	if time.Since(*importedAt) > s.maxAge() {
		return rec.EFOSSinVerificar, "La lista 69-B importada ya no está vigente; el emisor queda sin verificar hasta reimportarla."
	}
	switch situacion {
	case "definitivo":
		return rec.EFOSDefinitivo, "RFC emisor en lista 69-B como definitivo según la lista importada el " + importedAt.Format("2006-01-02") + "."
	case "presunto":
		return rec.EFOSPresunto, "RFC emisor en lista 69-B como presunto según la lista importada el " + importedAt.Format("2006-01-02") + "."
	case "desvirtuado", "sentencia_favorable":
		return rec.EFOSNoListado, "RFC emisor apareció en la lista 69-B como " + strings.ReplaceAll(situacion, "_", " ") + "; no está en el supuesto según la lista importada el " + importedAt.Format("2006-01-02") + "."
	default:
		return rec.EFOSNoListado, "RFC emisor no aparece en la lista 69-B importada el " + importedAt.Format("2006-01-02") + "."
	}
}

// RefreshEFOSFromURL descarga la lista desde la fuente que el operador
// configuró y verificó (EFOS_69B_SOURCE_URL). Fail-closed: cualquier
// error de red, estado no-200, archivo enorme o CSV inválido conserva la
// lista anterior y devuelve error; nunca marca emisores limpios.
func (s CatalogService) RefreshEFOSFromURL(ctx context.Context, a Actor, sourceURL string) (*EFOSStatus, error) {
	if err := requireCatalogAdmin(a); err != nil {
		return nil, err
	}
	if strings.TrimSpace(sourceURL) == "" {
		return nil, shared.Validation("no hay fuente 69-B configurada; importa el archivo oficial que descargaste")
	}
	// Defensa en profundidad: aunque la configuración ya valida la URL,
	// aquí se revalida y el marcado se fija a IP pública. Una redirección
	// a https://169.254.169.254 o a LAN, o un hostname que resuelva a
	// IP privada (rebinding), no se sigue: se conserva la lista anterior.
	src, err := outbound.ValidatePublicURL(sourceURL, true)
	if err != nil {
		return nil, shared.Validation("la fuente 69-B configurada no es una URL https pública válida; se conserva la lista anterior")
	}
	client := outbound.PublicHTTPClient(60 * time.Second)
	if src.Scheme == "http" {
		// Solo loopback de prueba local (ValidatePublicURL ya lo acotó).
		client = &http.Client{Timeout: 60 * time.Second}
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return fmt.Errorf("demasiadas redirecciones")
		}
		if _, err := outbound.ValidatePublicURL(req.URL.String(), false); err != nil {
			return fmt.Errorf("la fuente 69-B redirigió a una dirección no pública")
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, nil)
	if err != nil {
		return nil, shared.Validation("la fuente 69-B configurada no es una URL válida")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, shared.Validation("no se pudo descargar la lista 69-B de la fuente configurada; se conserva la lista anterior y ningún emisor se marca limpio por este intento")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, shared.Validation(fmt.Sprintf("la fuente 69-B configurada respondió %d; se conserva la lista anterior", resp.StatusCode))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (32<<20)+1))
	if err != nil || len(data) > 32<<20 {
		return nil, shared.Validation("la lista 69-B descargada es demasiado grande o no se pudo leer; se conserva la lista anterior")
	}
	return s.ImportEFOS(ctx, a, "fuente configurada por el operador", data)
}
