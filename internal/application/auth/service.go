package auth

import (
	"context"
	"fmt"
	"regexp"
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
	// bcrypt trunca a 72 bytes: más larga daría equivalencias silenciosas.
	if len(pw) < 10 || len(pw) > 72 {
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

const passwordMsg = "la contraseña debe tener entre 10 y 72 caracteres, con mayúscula, minúscula, número y símbolo (ejemplo: ClaveSegura2026!)"

var emailRe = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

func validEmail(email string) bool {
	email = strings.TrimSpace(email)
	return len(email) <= 254 && emailRe.MatchString(email)
}

// dummyHash: comparar contra esto cuando el correo no existe, para que el
// tiempo de respuesta no revele qué cuentas existen (enumeración).
const dummyHash = "$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"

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
	if strings.TrimSpace(companyName) == "" || strings.TrimSpace(name) == "" || len(companyName) > 200 || len(name) > 200 {
		return nil, nil, nil, shared.Validation("el nombre de la empresa y tu nombre son obligatorios")
	}
	if !reconciliation.ValidRFC(rfc) {
		return nil, nil, nil, shared.Validation("el RFC de la empresa no tiene un formato válido (ejemplo: ABC010101AA1)")
	}
	if !validEmail(email) {
		return nil, nil, nil, shared.Validation("el correo no es válido")
	}
	if !ValidPassword(password) {
		return nil, nil, nil, shared.Validation(passwordMsg)
	}
	// Pre-chequeo antes de crear la empresa: si el correo ya existe no se
	// deja una empresa huérfana ocupando el RFC, y el conflicto es genérico
	// (no se confirma por separado si existe el RFC o el correo).
	if existing, err := s.Users.GetUserByEmail(ctx, strings.ToLower(strings.TrimSpace(email))); err == nil && existing != nil {
		return nil, nil, nil, shared.Conflict("ya existe una empresa o una cuenta con esos datos; inicia sesión o pide acceso al administrador")
	}
	if existing, err := s.Tenants.GetByRFC(ctx, rfc); err == nil && existing != nil {
		return nil, nil, nil, shared.Conflict("ya existe una empresa o una cuenta con esos datos; inicia sesión o pide acceso al administrador")
	}
	t := &tenant.Tenant{ID: security.NewID(), Name: strings.TrimSpace(companyName), RFC: rfc}
	if err := s.Tenants.Create(ctx, t); err != nil {
		if err == shared.ErrConflict || strings.Contains(err.Error(), "ya existe") {
			return nil, nil, nil, shared.Conflict("ya existe una empresa o una cuenta con esos datos; inicia sesión o pide acceso al administrador")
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
		return nil, nil, nil, shared.Conflict("ya existe una empresa o una cuenta con esos datos; inicia sesión o pide acceso al administrador")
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
	if len(device) > 200 {
		device = device[:200]
	}
	// Forma acotada antes de tocar la base: un correo/clave enormes no
	// deben convertirse en consulta cara ni en atajo de tiempo. Se quema
	// el mismo bcrypt contra el hash señuelo y la respuesta es genérica.
	if len(strings.TrimSpace(email)) > 254 || len(password) > 72 {
		_ = s.Hasher.Compare(dummyHash, "clave-invalida")
		return nil, nil, nil, fmt.Errorf("%w: correo o contraseña incorrectos", shared.ErrUnauthorized)
	}
	u, err := s.Users.GetUserByEmail(ctx, strings.ToLower(strings.TrimSpace(email)))
	locked := err == nil && u != nil && u.LockedUntil != nil && time.Now().Before(*u.LockedUntil)
	hash := dummyHash
	if err == nil && u != nil {
		hash = u.PasswordHash
	}
	// La contraseña se comprueba SIEMPRE antes de hablar del bloqueo:
	// si no, cualquiera que conozca un correo aprende que la cuenta
	// existe y está bloqueada sin saber la clave (enumeración).
	passwordOK := s.Hasher.Compare(hash, password)
	if locked && passwordOK && u.Active {
		return nil, nil, nil, fmt.Errorf("%w: cuenta bloqueada temporalmente por intentos fallidos; espera unos minutos o pide al administrador que la desbloquee", shared.ErrUnauthorized)
	}
	if err != nil || !u.Active || !passwordOK {
		// Con la cuenta ya bloqueada no se registran más fallos: eso
		// extendería el bloqueo y permitiría dejar fuera a la víctima.
		if err == nil && u.Active && !locked {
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
		counter, totpOK := security.ValidTOTPCounter(secret, mfaCode)
		// Consumo atómico: el código solo vale si la UPDATE condicional
		// tocó 1 fila. Si el mismo código ya se gastó (repetición o
		// carrera), no se emite sesión; si la base falla, tampoco
		// (cerrado, no abierto).
		ok := false
		if derr == nil && totpOK && counter > u.MFALastCounter {
			consumed, cerr := s.Users.SetMFALastCounter(ctx, u.ID, counter)
			if cerr != nil {
				return nil, nil, nil, cerr
			}
			ok = consumed
		}
		if !ok && mfaCode != "" {
			// Recovery también atómico: se gasta en la misma UPDATE que
			// exige que el hash siga presente; nada de leer la lista,
			// quitar uno en memoria y reescribirla (resucitaba códigos).
			consumed, cerr := s.Users.ConsumeMFARecoveryCode(ctx, u.ID, security.HashToken(strings.ToUpper(strings.TrimSpace(mfaCode))))
			if cerr != nil {
				return nil, nil, nil, cerr
			}
			ok = consumed
		}
		if !ok {
			return nil, nil, nil, fmt.Errorf("%w: falta el código MFA de 6 dígitos o un código de recuperación", shared.ErrUnauthorized)
		}
	} else if s.MFARequiredRoles != "" {
		for _, role := range strings.Split(s.MFARequiredRoles, ",") {
			// Sin importar mayúsculas: Validate acepta "Admin" y aquí debe
			// exigirse igual; comparar exacto dejaba el MFA apagado en
			// silencio por un error de tecleo en la configuración.
			if strings.EqualFold(strings.TrimSpace(role), u.Role) {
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
	oldHash := security.HashToken(refreshToken)
	sess, err := s.Users.GetSessionByRefreshHash(ctx, oldHash)
	if err != nil {
		// Reuso de un refresh ya rotado = posible robo: se revoca la sesión.
		// Gracia de 30s: dos pestañas refrescando a la vez no es robo.
		if prev, perr := s.Users.GetSessionByPrevRefreshHash(ctx, oldHash); perr == nil && prev != nil && time.Since(prev.LastUsedAt) > 30*time.Second {
			_ = s.Users.RevokeSession(ctx, prev.TenantID, prev.UserID, prev.ID)
			s.audit(ctx, prev.TenantID, prev.UserID, "", "sesion_revocada_reuso_refresh", "Se detectó el reuso de un token de sesión ya rotado y la sesión se revocó por seguridad.")
		}
		return nil, fmt.Errorf("%w: la sesión expiró, inicia sesión de nuevo", shared.ErrUnauthorized)
	}
	if sess.RevokedAt != nil || time.Now().After(sess.ExpiresAt) {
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
	// Consumo atómico del refresh presentado: solo se emite si la
	// rotación tocó exactamente 1 fila exigiendo el hash viejo. Si otro
	// refresh ya ganó la carrera (o la sesión se revocó/expiró entre la
	// lectura y la UPDATE), este token ya no es el vigente y no emite.
	// No se revoca aquí: puede ser la segunda pestaña dentro de la
	// gracia de 30s; el reuso posterior lo detecta prev_refresh_hash.
	rotated, err := s.Users.UpdateSessionTokens(ctx, sess.ID, oldHash, security.HashToken(newRefresh), jti)
	if err != nil {
		return nil, err
	}
	if !rotated {
		return nil, fmt.Errorf("%w: la sesión expiró, inicia sesión de nuevo", shared.ErrUnauthorized)
	}
	access, err := s.JWT.Issue(security.Claims{
		Subject: u.ID, TenantID: u.TenantID, Role: u.Role, Email: u.Email, Name: u.Name, JTI: jti,
	})
	if err != nil {
		return nil, err
	}
	return &SessionTokens{AccessToken: access, RefreshToken: newRefresh, ExpiresAt: sess.ExpiresAt}, nil
}

// CreateUser crea cuentas del equipo con contraseña temporal que conoce
// quien la crea. Por eso NUNCA crea otro administrador: un admin alterno
// con clave conocida por el primero anula la segregación (nadie aprueba lo
// suyo si puede entrar como el otro). El administrador de la empresa es el
// del registro inicial; un segundo administrador requiere invitación con
// activación propia, que este producto aún no tiene, así que se bloquea.
func (s Service) CreateUser(ctx context.Context, tenantID, name, email, password, role string) (*domauth.User, error) {
	if role == domauth.RoleAdmin {
		return nil, shared.Validation("no se crea otro administrador con una contraseña que tú conoces: eso permitiría aprobar tus propios gastos entrando como la otra cuenta. Crea la cuenta como contador, aprobador, digitalizador o lectura")
	}
	if !domauth.ValidRole(role) {
		return nil, shared.Validation("el rol debe ser admin, contador, aprobador, digitalizador o lectura")
	}
	if strings.TrimSpace(name) == "" || len(name) > 200 {
		return nil, shared.Validation("el nombre es obligatorio")
	}
	if !validEmail(email) {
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

// UserUpdate es la edición que hace el administrador sobre un usuario.
// Punteros: nil = ese campo no se toca.
type UserUpdate struct {
	Name   *string
	Role   *string
	Active *bool
}

func validUserName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 200 {
		return "", shared.Validation("el nombre es obligatorio y debe tener máximo 200 caracteres")
	}
	return name, nil
}

// UpdateOwnProfile: Mi perfil. Cada quien edita solo su nombre; correo,
// rol y estado no se tocan desde aquí (el DTO ni siquiera los acepta).
func (s Service) UpdateOwnProfile(ctx context.Context, tenantID, userID, name string) (*domauth.User, error) {
	name, err := validUserName(name)
	if err != nil {
		return nil, err
	}
	u, err := s.Users.UpdateUserName(ctx, tenantID, userID, name)
	if err != nil {
		return nil, err
	}
	s.audit(ctx, tenantID, u.ID, u.Name, "perfil_actualizado",
		fmt.Sprintf("%s actualizó su nombre en Mi perfil.", u.Name))
	return u, nil
}

// AdminUpdateUser: solo el administrador edita nombre/rol y desactiva o
// reactiva usuarios de su empresa. Desactivar no borra historial: el
// usuario queda inactivo, sus sesiones se revocan al instante y puede
// reactivarse. Guardas: nadie se desactiva ni se cambia su propio rol, y
// la empresa nunca se queda sin administrador activo.
func (s Service) AdminUpdateUser(ctx context.Context, tenantID, actorID, actorName, actorRole, targetID string, up UserUpdate) (*domauth.User, error) {
	if actorRole != domauth.RoleAdmin {
		return nil, shared.Forbidden("solo el administrador puede editar, desactivar o reactivar usuarios")
	}
	if up.Name == nil && up.Role == nil && up.Active == nil {
		return nil, shared.Validation("indica qué quieres cambiar: nombre, rol o estado (activo/inactivo)")
	}
	target, err := s.Users.GetUserByID(ctx, tenantID, targetID)
	if err != nil {
		return nil, err // 404 genérico: otra empresa no se distingue
	}
	name, role, active := target.Name, target.Role, target.Active
	if up.Name != nil {
		if name, err = validUserName(*up.Name); err != nil {
			return nil, err
		}
	}
	if up.Role != nil {
		role = strings.TrimSpace(*up.Role)
		if !domauth.ValidRole(role) {
			return nil, shared.Validation("el rol debe ser admin, contador, aprobador, digitalizador o lectura")
		}
	}
	if up.Active != nil {
		active = *up.Active
	}
	// Promover a administrador a una cuenta cuya contraseña temporal creó
	// el propio administrador es el mismo atajo que crear el admin alterno:
	// se bloquea. Editar/reactivar a quien ya era administrador sí se puede.
	if role == domauth.RoleAdmin && target.Role != domauth.RoleAdmin {
		return nil, shared.Validation("no se promueve a administrador una cuenta creada con contraseña temporal conocida; el administrador es el del registro inicial y un segundo requiere activación propia")
	}
	if target.ID == actorID && (!active || role != target.Role) {
		return nil, shared.Conflict("no puedes desactivarte ni cambiar tu propio rol; pide a otro administrador que lo haga")
	}
	losesAdmin := target.Role == domauth.RoleAdmin && target.Active && (role != domauth.RoleAdmin || !active)
	if losesAdmin {
		n, err := s.Users.CountActiveAdmins(ctx, tenantID)
		if err != nil {
			return nil, err
		}
		if n <= 1 {
			return nil, shared.Conflict("la empresa debe conservar al menos un administrador activo")
		}
	}
	// Cambiar rol o desactivar corta las sesiones abiertas al instante;
	// reactivar no revive sesiones viejas: la persona entra de nuevo.
	revoke := !active || role != target.Role
	u, err := s.Users.UpdateUserAdmin(ctx, tenantID, target.ID, name, role, active, revoke)
	if err != nil {
		return nil, err
	}
	action, summary := "usuario_actualizado",
		fmt.Sprintf("%s actualizó a %s (%s): rol %s, estado %s.", actorName, u.Name, u.Email, u.Role, map[bool]string{true: "activo", false: "desactivado"}[u.Active])
	if target.Active && !u.Active {
		action = "usuario_desactivado"
		summary = fmt.Sprintf("%s desactivó a %s (%s) y revocó sus sesiones. Su historial se conserva.", actorName, u.Name, u.Email)
	} else if !target.Active && u.Active {
		action = "usuario_reactivado"
		summary = fmt.Sprintf("%s reactivó a %s (%s).", actorName, u.Name, u.Email)
	}
	s.audit(ctx, tenantID, actorID, actorName, action, summary)
	return u, nil
}
