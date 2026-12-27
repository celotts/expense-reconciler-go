package security

import (
	"errors"

	"golang.org/x/crypto/bcrypt"
)

type PasswordHasher struct{}

// bcrypt solo usa los primeros 72 bytes: sin este corte, dos contraseñas
// distintas que comparten prefijo de 72 bytes entrarían igual.
const maxPasswordBytes = 72

func (PasswordHasher) Hash(pw string) (string, error) {
	if len(pw) > maxPasswordBytes {
		return "", errors.New("la contraseña supera 72 bytes; usa una más corta")
	}
	b, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	return string(b), err
}
func (PasswordHasher) Compare(hash, pw string) bool {
	if len(pw) > maxPasswordBytes {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}
