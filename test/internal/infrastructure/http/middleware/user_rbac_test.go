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

// Editar/desactivar usuarios es solo del administrador: nivel inferior
// recibe 403 en español auditado (también por Postman). Mi perfil sí es
// de todos los roles con sesión.
func TestUsuariosSoloAdminYPerfilTodos403Auditado(t *testing.T) {
	jwt := security.JWTManager{Secret: []byte("secreto-de-prueba-largo-para-jwt"), TTL: time.Hour}
	var audits []string
	audit := func(_ context.Context, tenantID, actorID, actorName, action, summary string) {
		audits = append(audits, tenantID+"|"+actorID+"|"+action+"|"+summary)
	}
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	adminOnly := middleware.Authenticator{JWT: jwt}.Handler(
		middleware.RequireRoleAudited([]string{"admin"}, audit)(next))
	allRoles := middleware.Authenticator{JWT: jwt}.Handler(
		middleware.RequireRoleAudited([]string{"admin", "contador", "digitalizador", "aprobador", "lectura"}, audit)(next))

	tokenFor := func(role string) string {
		token, err := jwt.Issue(security.Claims{Subject: "u-" + role, TenantID: "t1", Role: role, Name: role, JTI: "j-" + role})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	for _, role := range []string{"contador", "aprobador", "digitalizador", "lectura"} {
		req := httptest.NewRequest(http.MethodPut, "/api/users/u-1", strings.NewReader(`{"active":false}`))
		req.Header.Set("Authorization", "Bearer "+tokenFor(role))
		rec := httptest.NewRecorder()
		adminOnly.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "tu rol no tiene permiso") {
			t.Fatalf("rol %s editando usuarios debe recibir 403 en español, fue %d %s", role, rec.Code, rec.Body.String())
		}
		// Mi perfil sí lo puede usar cualquier rol.
		req = httptest.NewRequest(http.MethodPut, "/api/me", strings.NewReader(`{"name":"Mi Nombre"}`))
		req.Header.Set("Authorization", "Bearer "+tokenFor(role))
		rec = httptest.NewRecorder()
		allRoles.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("rol %s sí entra a Mi perfil, fue %d", role, rec.Code)
		}
	}
	if len(audits) != 4 {
		t.Fatalf("cada intento rechazado debe auditarse: %v", audits)
	}
	for _, a := range audits {
		if !strings.Contains(a, "acceso_denegado") || !strings.Contains(a, "/api/users/u-1") {
			t.Fatalf("auditoría incompleta: %s", a)
		}
	}
	req := httptest.NewRequest(http.MethodPut, "/api/users/u-1", strings.NewReader(`{"active":false}`))
	req.Header.Set("Authorization", "Bearer "+tokenFor("admin"))
	rec := httptest.NewRecorder()
	adminOnly.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin sí edita usuarios, fue %d", rec.Code)
	}
}
