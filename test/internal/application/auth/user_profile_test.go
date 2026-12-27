package auth_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	appauth "expense-reconciler-go/internal/application/auth"
	domauth "expense-reconciler-go/internal/domain/auth"
	"expense-reconciler-go/internal/domain/shared"
)

// fakeUsers: memoria, acotado por empresa como el repo real.
type fakeUsers struct {
	users       map[string]*domauth.User
	revokedFor  []string
	lastRevoke  bool
	updateCalls int
}

func (f *fakeUsers) byTenant(tenantID, id string) (*domauth.User, error) {
	u, ok := f.users[id]
	if !ok || u.TenantID != tenantID {
		return nil, shared.ErrNotFound
	}
	cp := *u
	return &cp, nil
}
func (f *fakeUsers) CreateUser(_ context.Context, u *domauth.User) error {
	cp := *u
	f.users[u.ID] = &cp
	return nil
}
func (f *fakeUsers) GetUserByEmail(_ context.Context, email string) (*domauth.User, error) {
	for _, u := range f.users {
		if u.Email == email {
			cp := *u
			return &cp, nil
		}
	}
	return nil, shared.ErrNotFound
}
func (f *fakeUsers) GetUserByID(_ context.Context, tenantID, id string) (*domauth.User, error) {
	return f.byTenant(tenantID, id)
}
func (f *fakeUsers) ListUsers(_ context.Context, tenantID string) ([]domauth.User, error) {
	out := []domauth.User{}
	for _, u := range f.users {
		if u.TenantID == tenantID {
			out = append(out, *u)
		}
	}
	return out, nil
}
func (f *fakeUsers) UpdateUserName(_ context.Context, tenantID, id, name string) (*domauth.User, error) {
	u, err := f.byTenant(tenantID, id)
	if err != nil {
		return nil, err
	}
	f.users[id].Name = name
	u.Name = name
	return u, nil
}
func (f *fakeUsers) UpdateUserAdmin(_ context.Context, tenantID, id, name, role string, active, revokeSessions bool) (*domauth.User, error) {
	u, err := f.byTenant(tenantID, id)
	if err != nil {
		return nil, err
	}
	f.updateCalls++
	f.lastRevoke = revokeSessions
	if revokeSessions {
		f.revokedFor = append(f.revokedFor, id)
	}
	stored := f.users[id]
	stored.Name, stored.Role, stored.Active = name, role, active
	u.Name, u.Role, u.Active = name, role, active
	return u, nil
}
func (f *fakeUsers) CountActiveAdmins(_ context.Context, tenantID string) (int, error) {
	n := 0
	for _, u := range f.users {
		if u.TenantID == tenantID && u.Role == domauth.RoleAdmin && u.Active {
			n++
		}
	}
	return n, nil
}
func (f *fakeUsers) CreateSession(context.Context, *domauth.Session) error { return nil }
func (f *fakeUsers) GetSessionByJTI(context.Context, string) (*domauth.Session, error) {
	return nil, shared.ErrNotFound
}
func (f *fakeUsers) GetSessionByRefreshHash(context.Context, string) (*domauth.Session, error) {
	return nil, shared.ErrNotFound
}
func (f *fakeUsers) UpdateSessionTokens(context.Context, string, string, string) error {
	return nil
}
func (f *fakeUsers) RevokeSession(context.Context, string, string, string) error { return nil }
func (f *fakeUsers) RevokeByJTI(context.Context, string) error                   { return nil }
func (f *fakeUsers) ListSessions(context.Context, string, string) ([]domauth.Session, error) {
	return nil, nil
}
func (f *fakeUsers) TouchSession(context.Context, string) error                { return nil }
func (f *fakeUsers) RecordFailedLogin(context.Context, string, int, int) error { return nil }
func (f *fakeUsers) ResetFailedLogins(context.Context, string) error           { return nil }
func (f *fakeUsers) UpdateMFA(context.Context, string, string, bool, string) error {
	return nil
}
func (f *fakeUsers) SetMFALastCounter(context.Context, string, int64) error { return nil }
func (f *fakeUsers) GetSessionByPrevRefreshHash(context.Context, string) (*domauth.Session, error) {
	return nil, shared.ErrNotFound
}

func profileFixture() (*fakeUsers, appauth.Service, *[]string) {
	fake := &fakeUsers{users: map[string]*domauth.User{
		"admin1": {ID: "admin1", TenantID: "t1", Name: "Admin Uno", Email: "admin@a.local", Role: domauth.RoleAdmin, Active: true},
		"digi1":  {ID: "digi1", TenantID: "t1", Name: "Digitalizador", Email: "digi@a.local", Role: domauth.RoleDigitalizador, Active: true},
		"otro1":  {ID: "otro1", TenantID: "t2", Name: "Otra Empresa", Email: "otro@b.local", Role: domauth.RoleAdmin, Active: true},
	}}
	audits := &[]string{}
	svc := appauth.Service{Users: fake, Audit: func(_ context.Context, _, _, _, action, summary string) {
		*audits = append(*audits, action+"|"+summary)
	}}
	return fake, svc, audits
}

func strptr(s string) *string { return &s }
func boolptr(b bool) *bool    { return &b }

func TestMiPerfilSoloNombrePropio(t *testing.T) {
	fake, svc, audits := profileFixture()
	u, err := svc.UpdateOwnProfile(context.Background(), "t1", "digi1", "  Nombre Nuevo  ")
	if err != nil {
		t.Fatal(err)
	}
	if u.Name != "Nombre Nuevo" || fake.users["digi1"].Name != "Nombre Nuevo" {
		t.Fatalf("nombre no actualizado: %+v", u)
	}
	if u.Role != domauth.RoleDigitalizador || !u.Active {
		t.Fatal("Mi perfil no debe tocar rol ni estado")
	}
	if _, err := svc.UpdateOwnProfile(context.Background(), "t1", "digi1", "   "); !errors.Is(err, shared.ErrValidation) {
		t.Fatalf("nombre vacío debe ser validación, fue %v", err)
	}
	if _, err := svc.UpdateOwnProfile(context.Background(), "t1", "otro1", "X"); !errors.Is(err, shared.ErrNotFound) {
		t.Fatalf("usuario de otra empresa debe ser 404 genérico, fue %v", err)
	}
	if len(*audits) != 1 || !strings.Contains((*audits)[0], "perfil_actualizado") {
		t.Fatalf("auditoría de perfil: %v", *audits)
	}
}

func TestAdminEditaDesactivaYReactivaSinBorrar(t *testing.T) {
	fake, svc, audits := profileFixture()
	ctx := context.Background()
	// Editar nombre y rol: revoca sesiones por el cambio de rol.
	u, err := svc.AdminUpdateUser(ctx, "t1", "admin1", "Admin Uno", domauth.RoleAdmin, "digi1",
		appauth.UserUpdate{Name: strptr("Digi Contador"), Role: strptr(domauth.RoleContador)})
	if err != nil {
		t.Fatal(err)
	}
	if u.Name != "Digi Contador" || u.Role != domauth.RoleContador || !fake.lastRevoke {
		t.Fatalf("edición/rol/revocación: %+v revoke=%v", u, fake.lastRevoke)
	}
	// Desactivar: queda inactivo, sesiones revocadas, historial intacto.
	u, err = svc.AdminUpdateUser(ctx, "t1", "admin1", "Admin Uno", domauth.RoleAdmin, "digi1",
		appauth.UserUpdate{Active: boolptr(false)})
	if err != nil {
		t.Fatal(err)
	}
	if u.Active || fake.users["digi1"] == nil || !fake.lastRevoke {
		t.Fatalf("desactivar debe conservar al usuario y revocar: %+v", u)
	}
	// Reactivar: vuelve activo sin revivir sesiones viejas.
	u, err = svc.AdminUpdateUser(ctx, "t1", "admin1", "Admin Uno", domauth.RoleAdmin, "digi1",
		appauth.UserUpdate{Active: boolptr(true)})
	if err != nil {
		t.Fatal(err)
	}
	if !u.Active || fake.lastRevoke {
		t.Fatalf("reactivar: %+v revoke=%v", u, fake.lastRevoke)
	}
	joined := strings.Join(*audits, "\n")
	for _, want := range []string{"usuario_actualizado", "usuario_desactivado", "usuario_reactivado", "historial se conserva"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("auditoría sin %q: %s", want, joined)
		}
	}
}

func TestAdminUpdateUserGuardas(t *testing.T) {
	_, svc, _ := profileFixture()
	ctx := context.Background()
	// Nivel inferior no decide, ni por API/Postman (segunda barrera).
	if _, err := svc.AdminUpdateUser(ctx, "t1", "digi1", "Digi", domauth.RoleDigitalizador, "digi1",
		appauth.UserUpdate{Name: strptr("X")}); !errors.Is(err, shared.ErrForbidden) {
		t.Fatalf("digitalizador debe recibir forbidden, fue %v", err)
	}
	// Nadie se desactiva ni se cambia su propio rol (único admin además).
	if _, err := svc.AdminUpdateUser(ctx, "t1", "admin1", "Admin Uno", domauth.RoleAdmin, "admin1",
		appauth.UserUpdate{Active: boolptr(false)}); !errors.Is(err, shared.ErrConflict) {
		t.Fatalf("autodesactivarse debe ser conflicto, fue %v", err)
	}
	if _, err := svc.AdminUpdateUser(ctx, "t1", "admin1", "Admin Uno", domauth.RoleAdmin, "admin1",
		appauth.UserUpdate{Role: strptr(domauth.RoleContador)}); !errors.Is(err, shared.ErrConflict) {
		t.Fatalf("cambiarse el rol debe ser conflicto, fue %v", err)
	}
	// Otra empresa: 404 genérico, sin filtrar existencia.
	if _, err := svc.AdminUpdateUser(ctx, "t1", "admin1", "Admin Uno", domauth.RoleAdmin, "otro1",
		appauth.UserUpdate{Active: boolptr(false)}); !errors.Is(err, shared.ErrNotFound) {
		t.Fatalf("otra empresa debe ser 404, fue %v", err)
	}
	// Rol inválido y edición vacía.
	if _, err := svc.AdminUpdateUser(ctx, "t1", "admin1", "Admin Uno", domauth.RoleAdmin, "digi1",
		appauth.UserUpdate{Role: strptr("superusuario")}); !errors.Is(err, shared.ErrValidation) {
		t.Fatalf("rol inválido debe ser validación, fue %v", err)
	}
	if _, err := svc.AdminUpdateUser(ctx, "t1", "admin1", "Admin Uno", domauth.RoleAdmin, "digi1",
		appauth.UserUpdate{}); !errors.Is(err, shared.ErrValidation) {
		t.Fatalf("edición vacía debe ser validación, fue %v", err)
	}
}

// Nadie crea ni promueve un administrador alterno con clave conocida:
// anularía la segregación de aprobaciones.
func TestNoSeCreaNiPromueveOtroAdministrador(t *testing.T) {
	_, svc, _ := profileFixture()
	ctx := context.Background()
	if _, err := svc.CreateUser(ctx, "t1", "Admin Alterno", "alterno@a.local", "ClaveSegura2026!", domauth.RoleAdmin); !errors.Is(err, shared.ErrValidation) {
		t.Fatalf("crear admin alterno debe ser validación, fue %v", err)
	}
	if _, err := svc.AdminUpdateUser(ctx, "t1", "admin1", "Admin Uno", domauth.RoleAdmin, "digi1",
		appauth.UserUpdate{Role: strptr(domauth.RoleAdmin)}); !errors.Is(err, shared.ErrValidation) {
		t.Fatalf("promover a admin debe ser validación, fue %v", err)
	}
}
