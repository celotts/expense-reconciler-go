package auth

import "time"

const (
	RoleAdmin         = "admin"
	RoleContador      = "contador"
	RoleDigitalizador = "digitalizador"
	RoleAprobador     = "aprobador"
	RoleLectura       = "lectura"
	RoleOperador      = RoleDigitalizador // alias histórico
)

func ValidRole(r string) bool {
	return r == RoleAdmin || r == RoleContador || r == RoleDigitalizador || r == RoleAprobador || r == RoleLectura
}

type User struct {
	ID                string     `json:"id"`
	TenantID          string     `json:"tenant_id"`
	Name              string     `json:"name"`
	Email             string     `json:"email"`
	PasswordHash      string     `json:"-"`
	Role              string     `json:"role"`
	Active            bool       `json:"active"`
	FailedLogins      int        `json:"-"`
	LockedUntil       *time.Time `json:"-"`
	MFAEnabled        bool       `json:"mfa_enabled"`
	MFASecretEnc      string     `json:"-"`
	MFARecoveryHashes string     `json:"-"`
	MFALastCounter    int64      `json:"-"` // último contador TOTP aceptado (anti-repetición)
	CreatedAt         time.Time  `json:"created_at"`
}
