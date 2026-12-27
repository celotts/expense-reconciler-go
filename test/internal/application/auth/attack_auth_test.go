package auth_test

import (
	"context"
	"strings"
	"testing"
	"time"

	domauth "expense-reconciler-go/internal/domain/auth"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/domain/tenant"
	"expense-reconciler-go/internal/infrastructure/security"
)

// Validación defensiva local/demo (débil/medio/fuerte) de auth: solo
// fixtures, sin credenciales reales. Reusa fakeUsers/atomicService.

type attackTenants struct {
	created int
	byRFC   map[string]*tenant.Tenant
}

func (f *attackTenants) Create(_ context.Context, t *tenant.Tenant) error {
	f.created++
	if f.byRFC == nil {
		f.byRFC = map[string]*tenant.Tenant{}
	}
	f.byRFC[t.RFC] = t
	return nil
}
func (f *attackTenants) GetByID(_ context.Context, id string) (*tenant.Tenant, error) {
	return &tenant.Tenant{ID: id, Name: "Empresa Demo", RFC: "ABC010101AA1"}, nil
}
func (f *attackTenants) GetByRFC(_ context.Context, rfc string) (*tenant.Tenant, error) {
	if t, ok := f.byRFC[rfc]; ok {
		return t, nil
	}
	return nil, shared.ErrNotFound
}
func (f *attackTenants) Update(context.Context, *tenant.Tenant) error { return nil }

func attackUser(t *testing.T, locked bool) *fakeUsers {
	t.Helper()
	hash, err := security.PasswordHasher{}.Hash("ClaveSegura2026!")
	if err != nil {
		t.Fatal(err)
	}
	u := &domauth.User{
		ID: "u1", TenantID: "t1", Name: "Admin Demo", Email: "admin@demo.local",
		PasswordHash: hash, Role: domauth.RoleAdmin, Active: true,
	}
	if locked {
		until := time.Now().Add(10 * time.Minute)
		u.LockedUntil = &until
	}
	return &fakeUsers{
		users:      map[string]*domauth.User{"u1": u},
		sessions:   map[string]*domauth.Session{},
		prevHashes: map[string]string{},
	}
}

// Medio: conocer el correo de una cuenta bloqueada no debe revelar que
// existe ni que está bloqueada si no se sabe la contraseña.
func TestAttackLoginBloqueadoNoEnumera(t *testing.T) {
	svc := atomicService(attackUser(t, true))
	_, _, _, err := svc.Login(context.Background(), "admin@demo.local", "ClaveIncorrecta2026!", "web")
	if err == nil || !strings.Contains(err.Error(), "correo o contraseña incorrectos") ||
		strings.Contains(err.Error(), "bloqueada") {
		t.Fatalf("clave mala en cuenta bloqueada debe ser genérica: %v", err)
	}
	_, _, _, err = svc.Login(context.Background(), "admin@demo.local", "ClaveSegura2026!", "web")
	if err == nil || !strings.Contains(err.Error(), "bloqueada") {
		t.Fatalf("clave buena en cuenta bloqueada debe decir bloqueo: %v", err)
	}
	_, _, _, err = svc.Login(context.Background(), "nadie@demo.local", "ClaveIncorrecta2026!", "web")
	if err == nil || !strings.Contains(err.Error(), "correo o contraseña incorrectos") {
		t.Fatalf("correo inexistente debe ser genérico: %v", err)
	}
}

// Fuerte (configuración): MFA_REQUIRED_ROLES con mayúsculas no debe apagar
// el MFA en silencio.
func TestAttackMFARequiredRolesMayusculasNoApaga(t *testing.T) {
	svc := atomicService(attackUser(t, false))
	svc.MFARequiredRoles = " Admin , Contador "
	_, _, _, err := svc.Login(context.Background(), "admin@demo.local", "ClaveSegura2026!", "web")
	if err == nil || !strings.Contains(err.Error(), "exige MFA") {
		t.Fatalf("rol admin con MFA requerido debe bloquear sin MFA: %v", err)
	}
}

// Débil: registrar con correo/RFC ya existentes no crea empresa huérfana
// ocupando el RFC ni confirma por separado qué dato ya existe.
func TestAttackRegisterNoCreaEmpresaHuerfana(t *testing.T) {
	tenants := &attackTenants{byRFC: map[string]*tenant.Tenant{
		"AAA010101AA1": {ID: "t0", Name: "Empresa A", RFC: "AAA010101AA1"},
	}}
	svc := atomicService(attackUser(t, false))
	svc.Tenants = tenants
	_, _, _, err := svc.Register(context.Background(), "Empresa Nueva", "BBB010101BB1", "Admin", "admin@demo.local", "ClaveSegura2026!")
	if err == nil || tenants.created != 0 {
		t.Fatalf("correo existente: err=%v empresas creadas=%d", err, tenants.created)
	}
	_, _, _, err = svc.Register(context.Background(), "Empresa Nueva", "AAA010101AA1", "Admin", "nuevo@demo.local", "ClaveSegura2026!")
	if err == nil || tenants.created != 0 {
		t.Fatalf("RFC existente: err=%v empresas creadas=%d", err, tenants.created)
	}
	if strings.Contains(err.Error(), "RFC") || strings.Contains(err.Error(), "correo") {
		t.Fatalf("conflicto debe ser genérico, sin enumerar: %v", err)
	}
}

// Débil/DoS acotado: correo o clave enormes responden genérico sin tocar
// la base con una consulta desproporcionada.
func TestAttackLoginFormaEnormeGenerico(t *testing.T) {
	svc := atomicService(attackUser(t, false))
	_, _, _, err := svc.Login(context.Background(), strings.Repeat("a", 300)+"@demo.local", "ClaveSegura2026!", "web")
	if err == nil || !strings.Contains(err.Error(), "correo o contraseña incorrectos") {
		t.Fatalf("correo enorme debe ser genérico: %v", err)
	}
	_, _, _, err = svc.Login(context.Background(), "admin@demo.local", strings.Repeat("A", 500), "web")
	if err == nil || !strings.Contains(err.Error(), "correo o contraseña incorrectos") {
		t.Fatalf("clave enorme debe ser genérica: %v", err)
	}
}
