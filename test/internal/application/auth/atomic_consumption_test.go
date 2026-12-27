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
	"expense-reconciler-go/internal/domain/tenant"
	"expense-reconciler-go/internal/infrastructure/security"
)

// Consumo atómico: refresh, código TOTP y código de recuperación se
// gastan una sola vez, también cuando se presentan en carrera. El fake
// reproduce con mutex el CAS de las UPDATE condicionales de Postgres;
// la SQL real exige el hash/contador viejo y RowsAffected()==1.

type fakeTenantsAtomic struct{}

func (fakeTenantsAtomic) Create(context.Context, *tenant.Tenant) error { return nil }
func (fakeTenantsAtomic) GetByID(_ context.Context, id string) (*tenant.Tenant, error) {
	return &tenant.Tenant{ID: id, Name: "Empresa Demo", RFC: "ABC010101AA1"}, nil
}
func (fakeTenantsAtomic) GetByRFC(context.Context, string) (*tenant.Tenant, error) {
	return nil, shared.ErrNotFound
}
func (fakeTenantsAtomic) Update(context.Context, *tenant.Tenant) error { return nil }

func atomicService(fake *fakeUsers) appauth.Service {
	return appauth.Service{
		Tenants:      fakeTenantsAtomic{},
		Users:        fake,
		Hasher:       security.PasswordHasher{},
		JWT:          security.JWTManager{Secret: []byte("secreto-de-prueba-para-tests"), TTL: 15 * time.Minute},
		RefreshTTL:   24 * time.Hour,
		IdleTimeout:  15 * time.Minute,
		MFASecretKey: "clave-mfa-de-prueba",
	}
}

func TestRefreshConcurrenteSoloEmiteUnaVez(t *testing.T) {
	fake := &fakeUsers{
		users: map[string]*domauth.User{
			"u1": {ID: "u1", TenantID: "t1", Name: "Admin", Email: "admin@a.local", Role: domauth.RoleAdmin, Active: true},
		},
		sessions: map[string]*domauth.Session{
			"s1": {ID: "s1", TenantID: "t1", UserID: "u1", Device: "web",
				RefreshHash: security.HashToken("refresh-viejo"), AccessJTI: "jti-viejo",
				ExpiresAt: time.Now().Add(24 * time.Hour), LastUsedAt: time.Now()},
		},
		prevHashes: map[string]string{},
	}
	svc := atomicService(fake)

	const n = 8
	tokens := make([]*appauth.SessionTokens, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tokens[i], errs[i] = svc.Refresh(context.Background(), "refresh-viejo")
		}(i)
	}
	wg.Wait()

	ok := 0
	var winner *appauth.SessionTokens
	for i := 0; i < n; i++ {
		if errs[i] == nil {
			ok++
			winner = tokens[i]
		} else if !errors.Is(errs[i], shared.ErrUnauthorized) {
			t.Fatalf("el perdedor debe ser no autorizado, fue %v", errs[i])
		}
	}
	if ok != 1 || winner == nil || winner.AccessToken == "" || winner.RefreshToken == "" || winner.RefreshToken == "refresh-viejo" {
		t.Fatalf("solo un refresh debe emitir tokens nuevos; éxitos=%d ganador=%+v", ok, winner)
	}
	// El token viejo ya no sirve otra vez y el nuevo rota una vez más.
	if _, err := svc.Refresh(context.Background(), "refresh-viejo"); !errors.Is(err, shared.ErrUnauthorized) {
		t.Fatalf("reusar el refresh viejo debe fallar, fue %v", err)
	}
	if _, err := svc.Refresh(context.Background(), winner.RefreshToken); err != nil {
		t.Fatalf("el refresh nuevo debe rotar: %v", err)
	}
}

func TestUpdateSessionTokensExigeHashViejo(t *testing.T) {
	fake := &fakeUsers{
		users: map[string]*domauth.User{},
		sessions: map[string]*domauth.Session{
			"s1": {ID: "s1", TenantID: "t1", UserID: "u1",
				RefreshHash: security.HashToken("vigente"), AccessJTI: "jti1",
				ExpiresAt: time.Now().Add(time.Hour), LastUsedAt: time.Now()},
		},
		prevHashes: map[string]string{},
	}
	ctx := context.Background()
	rotated, err := fake.UpdateSessionTokens(ctx, "s1", security.HashToken("otro"), security.HashToken("nuevo"), "jti2")
	if err != nil || rotated {
		t.Fatalf("hash viejo distinto no debe rotar: rotated=%v err=%v", rotated, err)
	}
	if fake.sessions["s1"].RefreshHash != security.HashToken("vigente") {
		t.Fatal("la sesión no debió cambiar")
	}
	rotated, err = fake.UpdateSessionTokens(ctx, "s1", security.HashToken("vigente"), security.HashToken("nuevo"), "jti2")
	if err != nil || !rotated {
		t.Fatalf("hash viejo correcto debe rotar 1 fila: rotated=%v err=%v", rotated, err)
	}
	rotated, err = fake.UpdateSessionTokens(ctx, "s1", security.HashToken("vigente"), security.HashToken("tercero"), "jti3")
	if err != nil || rotated {
		t.Fatalf("el mismo hash viejo no se consume dos veces: rotated=%v err=%v", rotated, err)
	}
}

func mfaFixture(t *testing.T) (*fakeUsers, appauth.Service, string) {
	t.Helper()
	hasher := security.PasswordHasher{}
	pwHash, err := hasher.Hash("ClaveSegura2026!")
	if err != nil {
		t.Fatal(err)
	}
	secret := security.NewTOTPSecret()
	enc, err := security.EncryptSecret("clave-mfa-de-prueba", secret)
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeUsers{
		users: map[string]*domauth.User{
			"u1": {ID: "u1", TenantID: "t1", Name: "Admin", Email: "admin@a.local",
				PasswordHash: pwHash, Role: domauth.RoleAdmin, Active: true,
				MFAEnabled: true, MFASecretEnc: enc,
				MFARecoveryHashes: security.HashToken("CODIGO-UNO") + "," + security.HashToken("CODIGO-DOS")},
		},
		sessions:   map[string]*domauth.Session{},
		prevHashes: map[string]string{},
	}
	return fake, atomicService(fake), secret
}

func loginConcurrente(svc appauth.Service, code string, n int) (int, []error) {
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _, _, errs[i] = svc.LoginMFA(context.Background(), "admin@a.local", "ClaveSegura2026!", "web", code)
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		}
	}
	return ok, errs
}

func TestTOTPMismoCodigoConcurrenteSoloEntraUnaVez(t *testing.T) {
	_, svc, secret := mfaFixture(t)
	code, err := security.TOTPCode(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ok, errs := loginConcurrente(svc, code, 8)
	if ok != 1 {
		t.Fatalf("el mismo código TOTP debe entrar una sola vez; éxitos=%d errs=%v", ok, errs)
	}
	// Y tampoco se repite después, en su misma ventana.
	if _, _, _, err := svc.LoginMFA(context.Background(), "admin@a.local", "ClaveSegura2026!", "web", code); !errors.Is(err, shared.ErrUnauthorized) {
		t.Fatalf("repetir el código TOTP debe fallar, fue %v", err)
	}
}

func TestRecoveryMismoCodigoConcurrenteSoloEntraUnaVez(t *testing.T) {
	fake, svc, _ := mfaFixture(t)
	ok, errs := loginConcurrente(svc, "codigo-uno", 8)
	if ok != 1 {
		t.Fatalf("el mismo código de recuperación debe entrar una sola vez; éxitos=%d errs=%v", ok, errs)
	}
	stored := fake.users["u1"].MFARecoveryHashes
	if strings.Contains(stored, security.HashToken("CODIGO-UNO")) {
		t.Fatal("el código gastado no debe seguir guardado")
	}
	if !strings.Contains(stored, security.HashToken("CODIGO-DOS")) {
		t.Fatal("gastar un código no debe borrar ni resucitar los demás")
	}
	if _, _, _, err := svc.LoginMFA(context.Background(), "admin@a.local", "ClaveSegura2026!", "web", "CODIGO-UNO"); !errors.Is(err, shared.ErrUnauthorized) {
		t.Fatalf("reusar el recovery debe fallar, fue %v", err)
	}
	if _, _, _, err := svc.LoginMFA(context.Background(), "admin@a.local", "ClaveSegura2026!", "web", "CODIGO-DOS"); err != nil {
		t.Fatalf("el otro recovery sigue válido una vez: %v", err)
	}
}
