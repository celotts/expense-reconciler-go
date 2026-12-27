package auth_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	appauth "expense-reconciler-go/internal/application/auth"
	domauth "expense-reconciler-go/internal/domain/auth"
	"expense-reconciler-go/internal/domain/shared"
)

// fakeUsers: memoria, acotado por empresa como el repo real. El mutex
// reproduce la atomicidad de las UPDATE condicionales de Postgres:
// refresh, contador TOTP y recovery se consumen una sola vez en carrera.
type fakeUsers struct {
	mu          sync.Mutex
	users       map[string]*domauth.User
	sessions    map[string]*domauth.Session
	prevHashes  map[string]string // sessionID -> prev_refresh_hash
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
	f.mu.Lock()
	defer f.mu.Unlock()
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
func (f *fakeUsers) CreateSession(_ context.Context, s *domauth.Session) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sessions == nil {
		f.sessions = map[string]*domauth.Session{}
	}
	cp := *s
	if cp.LastUsedAt.IsZero() {
		cp.LastUsedAt = time.Now()
	}
	f.sessions[s.ID] = &cp
	return nil
}
func (f *fakeUsers) GetSessionByJTI(_ context.Context, jti string) (*domauth.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.sessions {
		if s.AccessJTI == jti {
			cp := *s
			return &cp, nil
		}
	}
	return nil, shared.ErrNotFound
}
func (f *fakeUsers) GetSessionByRefreshHash(_ context.Context, hash string) (*domauth.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.sessions {
		if s.RefreshHash == hash {
			cp := *s
			return &cp, nil
		}
	}
	return nil, shared.ErrNotFound
}

// UpdateSessionTokens: mismo CAS que Postgres (hash viejo + no revocada
// + no expirada, 1 fila o nada).
func (f *fakeUsers) UpdateSessionTokens(_ context.Context, id, oldRefreshHash, refreshHash, jti string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sessions[id]
	if !ok || oldRefreshHash == "" || s.RefreshHash != oldRefreshHash || s.RevokedAt != nil || !s.ExpiresAt.After(time.Now()) {
		return false, nil
	}
	if f.prevHashes == nil {
		f.prevHashes = map[string]string{}
	}
	f.prevHashes[id] = s.RefreshHash
	s.RefreshHash, s.AccessJTI, s.LastUsedAt = refreshHash, jti, time.Now()
	return true, nil
}
func (f *fakeUsers) RevokeSession(_ context.Context, tenantID, userID, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sessions[id]
	if !ok || s.TenantID != tenantID || s.UserID != userID {
		return shared.ErrNotFound
	}
	if s.RevokedAt == nil {
		now := time.Now()
		s.RevokedAt = &now
	}
	return nil
}
func (f *fakeUsers) RevokeByJTI(_ context.Context, jti string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.sessions {
		if s.AccessJTI == jti && s.RevokedAt == nil {
			now := time.Now()
			s.RevokedAt = &now
		}
	}
	return nil
}
func (f *fakeUsers) ListSessions(_ context.Context, tenantID, userID string) ([]domauth.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []domauth.Session{}
	for _, s := range f.sessions {
		if s.TenantID == tenantID && s.UserID == userID && s.RevokedAt == nil {
			out = append(out, *s)
		}
	}
	return out, nil
}
func (f *fakeUsers) TouchSession(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.sessions[id]; ok && s.RevokedAt == nil {
		s.LastUsedAt = time.Now()
	}
	return nil
}
func (f *fakeUsers) RecordFailedLogin(context.Context, string, int, int) error { return nil }
func (f *fakeUsers) ResetFailedLogins(context.Context, string) error           { return nil }
func (f *fakeUsers) UpdateMFA(_ context.Context, userID, secretEnc string, enabled bool, recoveryHashes string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u, ok := f.users[userID]; ok {
		u.MFASecretEnc, u.MFAEnabled, u.MFARecoveryHashes = secretEnc, enabled, recoveryHashes
	}
	return nil
}

// SetMFALastCounter: mismo condicional que Postgres (solo avanza).
func (f *fakeUsers) SetMFALastCounter(_ context.Context, userID string, counter int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.users[userID]
	if !ok || u.MFALastCounter >= counter {
		return false, nil
	}
	u.MFALastCounter = counter
	return true, nil
}

// ConsumeMFARecoveryCode: mismo consumo atómico que Postgres.
func (f *fakeUsers) ConsumeMFARecoveryCode(_ context.Context, userID, recoveryHash string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.users[userID]
	if !ok || !u.MFAEnabled || recoveryHash == "" {
		return false, nil
	}
	hashes := strings.Split(u.MFARecoveryHashes, ",")
	for i, h := range hashes {
		if h == recoveryHash {
			u.MFARecoveryHashes = strings.Join(append(hashes[:i], hashes[i+1:]...), ",")
			return true, nil
		}
	}
	return false, nil
}
func (f *fakeUsers) GetSessionByPrevRefreshHash(_ context.Context, hash string) (*domauth.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if hash == "" {
		return nil, shared.ErrNotFound
	}
	for id, prev := range f.prevHashes {
		if prev == hash {
			if s, ok := f.sessions[id]; ok && s.RevokedAt == nil {
				cp := *s
				return &cp, nil
			}
		}
	}
	return nil, shared.ErrNotFound
}

func profileFixture() (*fakeUsers, appauth.Service, *[]string) {
	fake := &fakeUsers{sessions: map[string]*domauth.Session{}, prevHashes: map[string]string{}, users: map[string]*domauth.User{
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
