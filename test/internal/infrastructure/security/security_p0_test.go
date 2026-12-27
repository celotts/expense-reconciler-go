package security_test

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	security "expense-reconciler-go/internal/infrastructure/security"
)

func TestP0PasswordMas72BytesNoTrunca(t *testing.T) {
	h := security.PasswordHasher{}
	long := strings.Repeat("a", 72) + "extra"
	if _, err := h.Hash(long); err == nil {
		t.Fatal("hash de contraseña >72 bytes debe rechazarse")
	}
	hash, err := h.Hash(strings.Repeat("a", 72))
	if err != nil {
		t.Fatal(err)
	}
	if h.Compare(hash, long) {
		t.Fatal("contraseña con mismo prefijo de 72 bytes no debe entrar")
	}
}

func TestP0EncryptSecretV2YCompatibilidad(t *testing.T) {
	enc, err := security.EncryptSecret("material", "secreto-totp")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(enc, "v2:") {
		t.Fatalf("formato nuevo debe ser v2: %s", enc)
	}
	plain, err := security.DecryptSecret("material", enc)
	if err != nil || plain != "secreto-totp" {
		t.Fatalf("v2 no descifra: %q %v", plain, err)
	}
	// Formato anterior (sin prefijo, clave = SHA256(material)) sigue
	// descifrando: los MFA ya enrolados no se rompen.
	key := sha256.Sum256([]byte("material"))
	block, _ := aes.NewCipher(key[:])
	g, _ := cipher.NewGCM(block)
	nonce := make([]byte, g.NonceSize())
	old := base64.StdEncoding.EncodeToString(g.Seal(nonce, nonce, []byte("secreto-totp"), nil))
	plain, err = security.DecryptSecret("material", old)
	if err != nil || plain != "secreto-totp" {
		t.Fatalf("formato anterior no descifra: %q %v", plain, err)
	}
}

func TestP0JWTVidaMaxima(t *testing.T) {
	m := security.JWTManager{Secret: []byte("secreto-de-prueba-0123456789abcdef"), TTL: 24 * time.Hour}
	if _, err := m.Issue(security.Claims{Subject: "u1", TenantID: "t1", Role: "admin", JTI: "j1"}); err == nil {
		t.Fatal("emitir access token de 24h debe rechazarse")
	}
}
