package handlers_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/infrastructure/http/handlers"
)

func TestParsePageValidaYRechaza(t *testing.T) {
	sorts := map[string]string{"fecha": ""}
	req := httptest.NewRequest(http.MethodGet, "/api/audit?page=2&page_size=10&q=login&sort=fecha&dir=desc", nil)
	p, paginated, ok := handlers.ParsePageForTest(httptest.NewRecorder(), req, sorts, "fecha", "desc")
	if !ok || !paginated || p.Page != 2 || p.PageSize != 10 || p.Query != "login" || p.Offset() != 10 {
		t.Fatalf("page=%+v paginated=%v ok=%v", p, paginated, ok)
	}
	for _, u := range []string{"/api/audit?page=0", "/api/audit?page_size=101", "/api/audit?page=1&sort=malo", "/api/audit?page=1&dir=x"} {
		rec := httptest.NewRecorder()
		_, _, ok := handlers.ParsePageForTest(rec, httptest.NewRequest(http.MethodGet, u, nil), sorts, "fecha", "desc")
		if ok || rec.Code != http.StatusBadRequest {
			t.Fatalf("%s ok=%v code=%d", u, ok, rec.Code)
		}
	}
	_, paginated, ok = handlers.ParsePageForTest(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/audit", nil), sorts, "fecha", "desc")
	if !ok || paginated {
		t.Fatal("sin page debe conservar respuesta histórica")
	}
	if shared.TotalPages(500000, 25) != 20000 {
		t.Fatal("total pages")
	}
}
