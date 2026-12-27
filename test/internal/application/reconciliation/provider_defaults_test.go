package reconciliation_test

import (
	"testing"

	rec "expense-reconciler-go/internal/domain/reconciliation"
)

func TestCatalogProveedorNormalizaDefaults(t *testing.T) {
	it := rec.CatalogItem{
		Kind:               rec.CatalogProveedor,
		Code:               "abc010101aa1",
		Name:               "Proveedor Demo",
		DefaultAccountCode: " 601-01 ",
		DefaultCategory:    " oficina ",
		DefaultCostCenter:  " administracion ",
	}
	if msg := rec.ValidateCatalogItem(&it); msg != "" {
		t.Fatalf("no esperaba error de validación: %s", msg)
	}
	if it.Code != "ABC010101AA1" || it.RFC != "ABC010101AA1" {
		t.Fatalf("RFC/código no normalizado: %+v", it)
	}
	if it.DefaultAccountCode != "601-01" || it.DefaultCategory != "oficina" || it.DefaultCostCenter != "administracion" {
		t.Fatalf("defaults no normalizados: %+v", it)
	}
}
