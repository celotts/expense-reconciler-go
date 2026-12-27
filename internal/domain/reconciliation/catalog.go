package reconciliation

import (
	"regexp"
	"strings"
	"time"
)

// Catálogos de onboarding por empresa: la configuración con la que una
// empresa nueva empieza a operar (cuentas contables para entregar a
// contabilidad, categorías de gasto, centros de costo y proveedores).
// No es un ERP: son listas de códigos/nombres validados e importables,
// sin saldos ni pólizas.
const (
	CatalogCuentaContable = "cuenta_contable"
	CatalogCategoria      = "categoria"
	CatalogCentroCosto    = "centro_costo"
	CatalogProveedor      = "proveedor"
)

func ValidCatalogKind(kind string) bool {
	switch kind {
	case CatalogCuentaContable, CatalogCategoria, CatalogCentroCosto, CatalogProveedor:
		return true
	}
	return false
}

func CatalogKindLabel(kind string) string {
	switch kind {
	case CatalogCuentaContable:
		return "cuentas contables"
	case CatalogCategoria:
		return "categorías"
	case CatalogCentroCosto:
		return "centros de costo"
	case CatalogProveedor:
		return "proveedores"
	}
	return kind
}

type CatalogItem struct {
	ID                 string    `json:"id"`
	TenantID           string    `json:"tenant_id"`
	Kind               string    `json:"kind"`
	Code               string    `json:"code"`
	Name               string    `json:"name"`
	RFC                string    `json:"rfc,omitempty"`
	DefaultAccountCode string    `json:"default_account_code,omitempty"`
	DefaultCategory    string    `json:"default_category,omitempty"`
	DefaultCostCenter  string    `json:"default_cost_center,omitempty"`
	Active             bool      `json:"active"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

var catalogCodeRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._\-]{0,29}$`)

// ValidateCatalogItem normaliza y valida un renglón de catálogo. Devuelve
// el motivo en español ("" si es válido). Proveedor: el código ES su RFC
// (clave natural); si viene rfc aparte debe coincidir.
func ValidateCatalogItem(it *CatalogItem) string {
	it.Kind = strings.ToLower(strings.TrimSpace(it.Kind))
	it.Code = strings.TrimSpace(it.Code)
	it.Name = strings.TrimSpace(it.Name)
	it.RFC = NormalizeRFC(it.RFC)
	it.DefaultAccountCode = strings.TrimSpace(it.DefaultAccountCode)
	it.DefaultCategory = strings.TrimSpace(it.DefaultCategory)
	it.DefaultCostCenter = strings.TrimSpace(it.DefaultCostCenter)
	if !ValidCatalogKind(it.Kind) {
		return "el tipo de catálogo debe ser cuenta_contable, categoria, centro_costo o proveedor"
	}
	if it.Name == "" {
		return "falta el nombre"
	}
	if len(it.Name) > 200 {
		return "el nombre es demasiado largo (máximo 200 caracteres)"
	}
	if it.Kind == CatalogProveedor {
		if it.Code == "" {
			it.Code = it.RFC
		}
		it.Code = NormalizeRFC(it.Code)
		if !ValidRFC(it.Code) {
			return "el proveedor necesita un RFC válido como código"
		}
		if it.RFC != "" && it.RFC != it.Code {
			return "el RFC del proveedor no coincide con su código"
		}
		it.RFC = it.Code
		return ""
	}
	if it.Code == "" {
		return "falta el código"
	}
	if !catalogCodeRe.MatchString(it.Code) {
		return "el código solo puede traer letras, números, punto, guión y guión bajo (máximo 30)"
	}
	it.RFC = ""
	return ""
}

// Estados del sello CFDI y de la revisión 69-B/EFOS (espejo de los CHECK
// de la migración 000019). "sin_verificar" nunca equivale a limpio.
const (
	SealVerificado   = "verificado"
	SealInvalido     = "invalido"
	SealSinVerificar = "sin_verificar"
	SealNoAplica     = "no_aplica"

	EFOSSinVerificar = "sin_verificar"
	EFOSNoListado    = "no_listado"
	EFOSPresunto     = "presunto"
	EFOSDefinitivo   = "definitivo"
)

func NormalizeSealStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case SealVerificado, SealInvalido, SealSinVerificar, SealNoAplica:
		return strings.ToLower(strings.TrimSpace(s))
	}
	return SealSinVerificar
}

func NormalizeEFOSStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case EFOSSinVerificar, EFOSNoListado, EFOSPresunto, EFOSDefinitivo:
		return strings.ToLower(strings.TrimSpace(s))
	}
	return EFOSSinVerificar
}

// FiscalBlockReason: motivo fiscal duro por el que un CFDI no puede
// aprobarse/validarse como gasto deducible ("" si no hay bloqueo duro).
// Sello inválido o emisor en 69-B presunto/definitivo bloquean siempre;
// "sin verificar" bloquea la deducibilidad (applyAccounting) pero no
// convierte el gasto en imposible de registrar en revisión.
func (d Document) FiscalBlockReason() string {
	if NormalizeSealStatus(d.CFDISealStatus) == SealInvalido {
		return "el sello del CFDI no verificó contra su certificado y cadena original: el XML pudo alterarse o no es auténtico; pide al proveedor que lo reexpida"
	}
	switch NormalizeEFOSStatus(d.EFOSStatus) {
	case EFOSDefinitivo:
		return "el RFC emisor está en la lista 69-B del SAT como definitivo (operaciones inexistentes): no es deducible; no lo apruebes como gasto"
	case EFOSPresunto:
		return "el RFC emisor está en la lista 69-B del SAT como presunto: queda en revisión y no es deducible hasta que se desvirtúe"
	}
	return ""
}
