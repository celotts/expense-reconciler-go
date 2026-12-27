package auth

import "context"

type Repository interface {
	CreateUser(ctx context.Context, u *User) error
	GetUserByEmail(ctx context.Context, email string) (*User, error)
	GetUserByID(ctx context.Context, tenantID, id string) (*User, error)
	ListUsers(ctx context.Context, tenantID string) ([]User, error)
	UpdateUserName(ctx context.Context, tenantID, id, name string) (*User, error)
	// UpdateUserAdmin actualiza nombre/rol/activo en una transacción; si
	// revokeSessions, revoca todas las sesiones del usuario en la misma
	// transacción (desactivar o cambiar rol corta el acceso al instante).
	// Nunca borra el usuario ni su historial.
	UpdateUserAdmin(ctx context.Context, tenantID, id, name, role string, active, revokeSessions bool) (*User, error)
	CountActiveAdmins(ctx context.Context, tenantID string) (int, error)
	CreateSession(ctx context.Context, s *Session) error
	GetSessionByJTI(ctx context.Context, jti string) (*Session, error)
	GetSessionByRefreshHash(ctx context.Context, hash string) (*Session, error)
	// UpdateSessionTokens rota solo si refresh_hash sigue siendo el viejo
	// presentado (consumo atómico): true únicamente si actualizó 1 fila.
	// Dos refresh concurrentes con el mismo token: uno gana, el otro no
	// debe emitir tokens.
	UpdateSessionTokens(ctx context.Context, id, oldRefreshHash, refreshHash, jti string) (bool, error)
	RevokeSession(ctx context.Context, tenantID, userID, id string) error
	RevokeByJTI(ctx context.Context, jti string) error
	ListSessions(ctx context.Context, tenantID, userID string) ([]Session, error)
	TouchSession(ctx context.Context, id string) error
	RecordFailedLogin(ctx context.Context, userID string, maxFailed int, lockoutMinutes int) error
	ResetFailedLogins(ctx context.Context, userID string) error
	UpdateMFA(ctx context.Context, userID, secretEnc string, enabled bool, recoveryHashes string) error
	// SetMFALastCounter consume el contador TOTP solo si es mayor que el
	// último aceptado (condicional en la misma UPDATE): true únicamente si
	// actualizó 1 fila. El mismo código en carrera se acepta una sola vez.
	SetMFALastCounter(ctx context.Context, userID string, counter int64) (bool, error)
	// ConsumeMFARecoveryCode quita ese hash de la lista en la misma UPDATE
	// que exige que siga presente y MFA activo: true únicamente si
	// actualizó 1 fila. Un código de recuperación se usa una sola vez,
	// también en carrera, y usar otro no resucita el ya consumido.
	ConsumeMFARecoveryCode(ctx context.Context, userID, recoveryHash string) (bool, error)
	GetSessionByPrevRefreshHash(ctx context.Context, hash string) (*Session, error)
}
