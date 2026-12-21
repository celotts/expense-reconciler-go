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
	UpdateSessionTokens(ctx context.Context, id, refreshHash, jti string) error
	RevokeSession(ctx context.Context, tenantID, userID, id string) error
	RevokeByJTI(ctx context.Context, jti string) error
	ListSessions(ctx context.Context, tenantID, userID string) ([]Session, error)
	TouchSession(ctx context.Context, id string) error
	RecordFailedLogin(ctx context.Context, userID string, maxFailed int, lockoutMinutes int) error
	ResetFailedLogins(ctx context.Context, userID string) error
	UpdateMFA(ctx context.Context, userID, secretEnc string, enabled bool, recoveryHashes string) error
	SetMFALastCounter(ctx context.Context, userID string, counter int64) error
	GetSessionByPrevRefreshHash(ctx context.Context, hash string) (*Session, error)
}
