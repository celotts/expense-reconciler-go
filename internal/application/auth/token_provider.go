package auth

import (
	"time"

	domauth "expense-reconciler-go/internal/domain/auth"
)

// TokenProvider issues access tokens; implemented by security.JWTManager adapter.
type TokenProvider interface {
	Issue(user *domauth.User, jti string) (string, error)
}

type SessionTokens struct {
	AccessToken  string
	RefreshToken string
	ExpiresAt    time.Time
}
