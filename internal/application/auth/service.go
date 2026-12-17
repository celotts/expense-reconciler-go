package auth

import (
	"context"
	"fmt"
	"strings"
	"time"

	domauth "expense-reconciler-go/internal/domain/auth"
	"expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/domain/tenant"
	"expense-reconciler-go/internal/infrastructure/security"
)

type Service struct {
	Tenants          tenant.Repository
	Users            domauth.Repository
	Hasher           security.PasswordHasher
	JWT              security.JWTManager
	RefreshTTL       time.Duration
	IdleTimeout      time.Duration
	AbsoluteTTL      time.Duration
	MaxFailedLogin   int
	Lockout          time.Duration
	Audit            func(ctx context.Context, tenantID, actorID, actorName, action, summary string)
	MFARequiredRoles string
	MFASecretKey     string
}

func (s Service) audit(ctx context.Context, tenantID, actorID, actorName, action, summary string) {
	if s.Audit != nil {
		s.Audit(ctx, tenantID, actorID, actorName, action, summary)
	}
}

func (s Service) absoluteExpiry() time.Time {
	exp := time.Now().Add(s.RefreshTTL)
	if s.AbsoluteTTL > 0 {
		if abs := time.Now().Add(s.AbsoluteTTL); abs.Before(exp) {
			exp = abs
		}
	}
	return exp
}
func (s Service) idle() time.Duration {
	if s.IdleTimeout > 0 {
		return s.IdleTimeout
	}
	return 15 * time.Minute
}

// ValidPassword: política mínima para empresa (10+, mayúscula, minúscula, número y símbolo).
func ValidPassword(pw string) bool {
	if len(pw) < 10 {
		return false
	}
	var up, low, dig, sym bool
	for _, r := range pw {
		switch {
		case r >= 'A' && r <= 'Z':
			up = true
		case r >= 'a' && r <= 'z':
			low = true
		case r >= '0' && r <= '9':
			dig = true
		default:
			sym = true
		}
	}
	return up && low && dig && sym
}

const passwordMsg = "la contraseña debe tener al menos 10 caracteres, con mayúscula, minúscula, número y símbolo (ejemplo: ClaveSegura2026!)"

func (s Service) startSession(ctx context.Context, user *domauth.User, device string) (*SessionTokens, error) {
	if device == "" {
		device = "web"
	}
	refresh := security.RandomToken()
	jti := security.NewID()
	sess := &domauth.Session{
		ID: security.NewID(), TenantID: user.TenantID, UserID: user.ID, Device: device,
		RefreshHash: security.HashToken(refresh), AccessJTI: jti,
		ExpiresAt: s.absoluteExpiry(),
	}
	if err := s.Users.CreateSession(ctx, sess); err != nil {
		return nil, err
	}
	access, err := s.JWT.Issue(security.Claims{
		Subject: user.ID, TenantID: user.TenantID, Role: user.Role,
		Email: user.Email, Name: user.Name, JTI: jti,
	})
	if err != nil {
		return nil, err
	}
	return &SessionTokens{AccessToken: access, RefreshToken: refresh, ExpiresAt: sess.ExpiresAt}, nil
}

func (s Service) Register(ctx context.Context, companyName, rfc, name, email, password string) (*domauth.User, *tenant.Tenant, *SessionTokens, error) {
	rfc = reconciliation.NormalizeRFC(rfc)
	if strings.TrimSpace(companyName) == "" || strings.TrimSpace(name) == "" {
		return nil, nil, nil, shared.Validation("el nombre de la empresa y tu nombre son obligatorios")
	}
	if !reconciliation.ValidRFC(rfc) {
		return nil, nil, nil, shared.Validation("el RFC de la empresa no tiene un formato válido (ejemplo: ABC010101AA1)")
	}
	if !strings.Contains(email, "@") {
		return nil, nil, nil, shared.Validation("el correo no es válido")
	}
	if !ValidPassword(password) {
		return nil, nil, nil, shared.Validation(passwordMsg)
	}
	t := &tenant.Tenant{ID: security.NewID(), Name: strings.TrimSpace(companyName), RFC: rfc}
	if err := s.Tenants.Create(ctx, t); err != nil {
		if err == shared.ErrConflict || strings.Contains(err.Error(), "ya existe") {
			return nil, nil, nil, shared.Conflict("ya existe una empresa registrada con ese RFC")
		}
		return nil, nil, nil, err
	}
	hash, err := s.Hasher.Hash(password)
	if err != nil {
		return nil, nil, nil, err
	}
	u := &domauth.User{
		ID: security.NewID(), TenantID: t.ID, Name: strings.TrimSpace(name),
		Email: strings.ToLower(strings.TrimSpace(email)), PasswordHash: hash,
		Role: domauth.RoleAdmin, Active: true,
	}
	if err := s.Users.CreateUser(ctx, u); err != nil {
		return nil, nil, nil, shared.Conflict("ya existe una cuenta con ese correo")
	}
	tokens, err := s.startSession(ctx, u, "web")
	if err != nil {
		return nil, nil, nil, err
	}
	s.audit(ctx, t.ID, u.ID, u.Name, "empresa_registrada", fmt.Sprintf("%s registró la empresa %s (%s) y quedó como administrador.", u.Name, t.Name, t.RFC))
	return u, t, tokens, nil
}

func (s Service) Login(ctx context.Context, email, password, device string) (*domauth.User, *tenant.Tenant, *SessionTokens, error) {
	return s.LoginMFA(ctx, email, password, device, "")
}
func (s Service) LoginMFA(ctx context.Context, email, password, device, mfaCode string) (*domauth.User, *tenant.Tenant, *SessionTokens, error) {
	u, err := s.Users.GetUserByEmail(ctx, strings.ToLower(strings.TrimSpace(email)))
	if err == nil && u.LockedUntil != nil && time.Now().Before(*u.LockedUntil) {
		return nil, nil, nil, fmt.Errorf("%w: cuenta bloqueada temporalmente por intentos fallidos; espera unos minutos o pide al administrador que la desbloquee", shared.ErrUnauthorized)
	}
	if err != nil || !u.Active || !s.Hasher.Compare(u.PasswordHash, password) {
		if err == nil && u.Active {
			maxF := s.MaxFailedLogin
			if maxF <= 0 {
				maxF = 5
			}
			lockMin := int(s.Lockout.Minutes())
			if lockMin <= 0 {
				lockMin = 15
			}
			_ = s.Users.RecordFailedLogin(ctx, u.ID, maxF, lockMin)
			s.audit(ctx, u.TenantID, u.ID, u.Name, "inicio_sesion_fallido", fmt.Sprintf("Intento de inicio de sesión fallido para %s.", u.Email))
		}
		return nil, nil, nil, fmt.Errorf("%w: correo o contraseña incorrectos", shared.ErrUnauthorized)
	}
	if u.MFAEnabled {
		secret, derr := security.DecryptSecret(s.MFASecretKey, u.MFASecretEnc)
		ok := derr == nil && security.ValidTOTP(secret, mfaCode)
		if !ok && mfaCode != "" {
			hashes := strings.Split(u.MFARecoveryHashes, ",")
			for i, h := range hashes {
				if h == security.HashToken(strings.ToUpper(strings.TrimSpace(mfaCode))) {
					ok = true
					hashes = append(hashes[:i], hashes[i+1:]...)
					_ = s.Users.UpdateMFA(ctx, u.ID, u.MFASecretEnc, true, strings.Join(hashes, ","))
					break
				}
			}
		}
		if !ok {
			return nil, nil, nil, fmt.Errorf("%w: falta el código MFA de 6 dígitos o un código de recuperación", shared.ErrUnauthorized)
		}
	} else if s.MFARequiredRoles != "" {
		for _, role := range strings.Split(s.MFARequiredRoles, ",") {
			if strings.TrimSpace(role) == u.Role {
				return nil, nil, nil, fmt.Errorf("%w: tu rol exige MFA; pide al administrador que lo active contigo antes de encender MFA_REQUIRED_ROLES", shared.ErrUnauthorized)
			}
		}
	}
	_ = s.Users.ResetFailedLogins(ctx, u.ID)
	t, err := s.Tenants.GetByID(ctx, u.TenantID)
	if err != nil {
		return nil, nil, nil, err
	}
	tokens, err := s.startSession(ctx, u, device)
	if err != nil {
		return nil, nil, nil, err
	}
	s.audit(ctx, u.TenantID, u.ID, u.Name, "inicio_sesion", fmt.Sprintf("%s inició sesión desde %s.", u.Name, deviceOr(device)))
	return u, t, tokens, nil
}
func deviceOr(d string) string {
	if d == "" {
		return "web"
	}
	return d
}

// Refresh rotates the refresh token: the old one stops working immediately.
func (s Service) Refresh(ctx context.Context, refreshToken string) (*SessionTokens, error) {
	sess, err := s.Users.GetSessionByRefreshHash(ctx, security.HashToken(refreshToken))
	if err != nil || sess.RevokedAt != nil || time.Now().After(sess.ExpiresAt) {
		return nil, fmt.Errorf("%w: la sesión expiró, inicia sesión de nuevo", shared.ErrUnauthorized)
	}
	if time.Since(sess.LastUsedAt) > s.idle() {
		_ = s.Users.RevokeSession(ctx, sess.TenantID, sess.UserID, sess.ID)
		return nil, fmt.Errorf("%w: tu sesión se cerró por inactividad, inicia sesión de nuevo", shared.ErrUnauthorized)
	}
	u, err := s.Users.GetUserByID(ctx, sess.TenantID, sess.UserID)
	if err != nil || !u.Active {
		return nil, shared.ErrUnauthorized
	}
	newRefresh := security.RandomToken()
	jti := security.NewID()
	if err := s.Users.UpdateSessionTokens(ctx, sess.ID, security.HashToken(newRefresh), jti); err != nil {
		return nil, err
	}
	access, err := s.JWT.Issue(security.Claims{
		Subject: u.ID, TenantID: u.TenantID, Role: u.Role, Email: u.Email, Name: u.Name, JTI: jti,
	})
	if err != nil {
		return nil, err
	}
	return &SessionTokens{AccessToken: access, RefreshToken: newRefresh, ExpiresAt: sess.ExpiresAt}, nil
}

func (s Service) CreateUser(ctx context.Context, tenantID, name, email, password, role string) (*domauth.User, error) {
	if !domauth.ValidRole(role) {
		return nil, shared.Validation("el rol debe ser admin, contador, aprobador, digitalizador o lectura")
	}
	if !strings.Contains(email, "@") {
		return nil, shared.Validation("el correo no es válido")
	}
	if !ValidPassword(password) {
		return nil, shared.Validation(passwordMsg)
	}
	hash, err := s.Hasher.Hash(password)
	if err != nil {
		return nil, err
	}
	u := &domauth.User{
		ID: security.NewID(), TenantID: tenantID, Name: strings.TrimSpace(name),
		Email: strings.ToLower(strings.TrimSpace(email)), PasswordHash: hash, Role: role, Active: true,
	}
	if err := s.Users.CreateUser(ctx, u); err != nil {
		return nil, shared.Conflict("ya existe una cuenta con ese correo")
	}
	return u, nil
}
