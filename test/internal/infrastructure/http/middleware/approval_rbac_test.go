package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"expense-reconciler-go/internal/infrastructure/http/middleware"
	"expense-reconciler-go/internal/infrastructure/security"
)

// La bandeja y las decisiones se protegen solo con rol admin: cualquier
// nivel inferior recibe 403 en español y el intento queda en auditoría.
func TestAprobacionesSoloAdmin403Auditado(t *testing.T) {
	jwt := security.JWTManager{Secret: []byte("secreto-de-prueba-largo-para-jwt"), TTL: time.Hour}
	var audits []string
	audit := func(_ context.Context, tenantID, actorID, actorName, action, summary string) {
		audits = append(audits, tenantID+"|"+actorID+"|"+action+"|"+summary)
	}
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	h := middleware.Authenticator{JWT: jwt}.Handler(
		middleware.RequireRoleAudited([]string{"admin"}, audit)(next))
	for _, role := range []string{"contador", "aprobador", "digitalizador", "lectura"} {
		token, err := jwt.Issue(security.Claims{Subject: "u-" + role, TenantID: "t1", Role: role, Name: role, JTI: "j-" + role})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, "/api/approvals/pending?page=1&page_size=10", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "tu rol no tiene permiso") {
			t.Fatalf("rol %s debe recibir 403 en español, fue %d %s", role, rec.Code, rec.Body.String())
		}
	}
	if len(audits) != 4 {
		t.Fatalf("cada intento rechazado debe auditarse: %v", audits)
	}
	for _, a := range audits {
		if !strings.Contains(a, "acceso_denegado") || !strings.Contains(a, "/api/approvals/pending") {
			t.Fatalf("auditoría incompleta: %s", a)
		}
	}
	token, err := jwt.Issue(security.Claims{Subject: "u-admin", TenantID: "t1", Role: "admin", Name: "Admin", JTI: "j-admin"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/approvals/pending?page=1&page_size=10", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin sí entra a la bandeja, fue %d", rec.Code)
	}
}
