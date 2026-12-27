package handlers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	appauth "expense-reconciler-go/internal/application/auth"
	domauth "expense-reconciler-go/internal/domain/auth"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/infrastructure/http/handlers"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
	"expense-reconciler-go/internal/infrastructure/security"
)

// Validación defensiva local/demo: CSRF con Origin bueno y Referer ajeno,
// y enrolar MFA con sesión robada pero sin contraseña. Solo fixtures.

type attackUsers struct {
	domauth.Repository
	user    *domauth.User
	updated bool
}

func (f *attackUsers) GetUserByID(_ context.Context, tenantID, id string) (*domauth.User, error) {
	if f.user.TenantID != tenantID || f.user.ID != id {
		return nil, shared.ErrNotFound
	}
	cp := *f.user
	return &cp, nil
}
func (f *attackUsers) UpdateMFA(_ context.Context, userID, secretEnc string, enabled bool, recoveryHashes string) error {
	f.updated = true
	f.user.MFASecretEnc = secretEnc
	f.user.MFAEnabled = enabled
	return nil
}

func TestAttackRefreshOriginBuenoRefererMalo(t *testing.T) {
	h := handlers.AuthHandler{}
	req := httptest.NewRequest(http.MethodPost, "http://localhost:8083/api/auth/refresh", nil)
	req.AddCookie(&http.Cookie{Name: "gr_csrf", Value: "token-csrf"})
	req.Header.Set("X-CSRF-Token", "token-csrf")
	req.Header.Set("Origin", "http://localhost:8083")
	req.Header.Set("Referer", "https://sitio-ajeno.example/pagina")
	rec := httptest.NewRecorder()
	h.Refresh(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Referer ajeno debe ser 403 aunque Origin sea bueno, fue %d", rec.Code)
	}
}

// Fuerte: una sesión robada sin la contraseña no enrola su propio MFA
// (persistencia y bloqueo del dueño); con la contraseña sí puede.
func TestAttackMFAEnrollExigeContrasena(t *testing.T) {
	hash, err := security.PasswordHasher{}.Hash("ClaveSegura2026!")
	if err != nil {
		t.Fatal(err)
	}
	fake := &attackUsers{user: &domauth.User{
		ID: "u1", TenantID: "t1", Name: "Admin Demo", Email: "admin@demo.local",
		PasswordHash: hash, Role: domauth.RoleAdmin, Active: true,
	}}
	jwt := security.JWTManager{Secret: []byte("secreto-de-prueba-0123456789abcdef"), TTL: 15 * time.Minute}
	authH := handlers.AuthHandler{
		Service: appauth.Service{Users: fake, Hasher: security.PasswordHasher{}, MFASecretKey: "clave-mfa-de-prueba"},
		Users:   fake,
	}
	actH := handlers.ActivationHandler{Auth: authH}
	h := middleware.Authenticator{JWT: jwt}.Handler(http.HandlerFunc(actH.MFAEnroll))
	token, err := jwt.Issue(security.Claims{Subject: "u1", TenantID: "t1", Role: domauth.RoleAdmin, JTI: "j1"})
	if err != nil {
		t.Fatal(err)
	}
	try := func(body string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/mfa/enroll", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := try(`{}`); code != http.StatusUnauthorized || fake.updated {
		t.Fatalf("enrolar sin contraseña debe ser 401 sin guardar secreto: code=%d updated=%v", code, fake.updated)
	}
	if code := try(`{"password":"ClaveIncorrecta2026!"}`); code != http.StatusUnauthorized || fake.updated {
		t.Fatalf("enrolar con clave mala debe ser 401 sin guardar secreto: code=%d updated=%v", code, fake.updated)
	}
	if code := try(`{"password":"ClaveSegura2026!"}`); code != http.StatusOK || !fake.updated {
		t.Fatalf("enrolar con clave buena debe ser 200: code=%d updated=%v", code, fake.updated)
	}
}
