package handlers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	apprec "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	handlers "expense-reconciler-go/internal/infrastructure/http/handlers"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
	"expense-reconciler-go/internal/infrastructure/security"
)

type catalogPageRepo struct {
	apprec.CatalogRepo
	tenantID string
	kind     string
	items    []rec.CatalogItem
}

func (r *catalogPageRepo) ListCatalogItemsPage(_ context.Context, tenantID, kind string, _ bool, p shared.PageRequest) ([]rec.CatalogItem, int64, error) {
	r.tenantID, r.kind = tenantID, kind
	start := p.Offset()
	if start >= len(r.items) {
		return []rec.CatalogItem{}, int64(len(r.items)), nil
	}
	end := start + p.PageSize
	if end > len(r.items) {
		end = len(r.items)
	}
	return r.items[start:end], int64(len(r.items)), nil
}

func TestCatalogListReturnsRequestedPageForTokenTenant(t *testing.T) {
	repo := &catalogPageRepo{items: []rec.CatalogItem{
		{ID: "1", Kind: "proveedor", Code: "A"},
		{ID: "2", Kind: "proveedor", Code: "B"},
		{ID: "3", Kind: "proveedor", Code: "C"},
	}}
	h := handlers.CatalogHandler{Service: apprec.CatalogService{Repo: repo}}
	jwt := security.JWTManager{Secret: []byte("secreto-de-prueba-suficiente"), TTL: time.Hour}
	token, err := jwt.Issue(security.Claims{Subject: "u1", TenantID: "tenant-demo", Role: "admin", Name: "Admin", JTI: "j1"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/catalogs?kind=proveedor&page=2&page_size=2&sort=nombre&dir=asc", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res := httptest.NewRecorder()
	middleware.Authenticator{JWT: jwt}.Handler(http.HandlerFunc(h.List)).ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}

	var body struct {
		Items      []rec.CatalogItem `json:"items"`
		Page       int               `json:"page"`
		PageSize   int               `json:"page_size"`
		Total      int               `json:"total"`
		TotalPages int               `json:"total_pages"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if repo.tenantID != "tenant-demo" || repo.kind != "proveedor" {
		t.Fatalf("filtros inesperados: tenant=%q kind=%q", repo.tenantID, repo.kind)
	}
	if body.Page != 2 || body.PageSize != 2 || body.Total != 3 || body.TotalPages != 2 || len(body.Items) != 1 || body.Items[0].Code != "C" {
		t.Fatalf("página incorrecta: %+v", body)
	}
}
