package security

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"strings"
	"time"
)

func NewTOTPSecret() string {
	b := make([]byte, 20)
	mustRand(b)
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
}
func TOTPCode(secret string, at time.Time) (string, error) {
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(strings.TrimSpace(secret)))
	if err != nil {
		return "", err
	}
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(at.Unix()/30))
	mac := hmac.New(sha1.New, key)
	mac.Write(counter[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	code := (binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff) % 1000000
	return fmt.Sprintf("%06d", code), nil
}
func ValidTOTP(secret, code string) bool {
	_, ok := ValidTOTPCounter(secret, code)
	return ok
}

// ValidTOTPCounter devuelve el contador (ventana de 30s) que coincidió,
// para rechazar la repetición del mismo código dentro de su ventana.
func ValidTOTPCounter(secret, code string) (int64, bool) {
	code = strings.TrimSpace(code)
	if len(code) != 6 {
		return 0, false
	}
	for _, d := range []time.Duration{-30 * time.Second, 0, 30 * time.Second} {
		at := time.Now().Add(d)
		c, err := TOTPCode(secret, at)
		if err == nil && hmac.Equal([]byte(c), []byte(code)) {
			return at.Unix() / 30, true
		}
	}
	return 0, false
}

// EncryptSecret v2: la clave se deriva con separación de dominio para
// que el material JWT no sea directamente la clave AES del MFA.
// DecryptSecret acepta v2 y el formato anterior (sin prefijo), para no
// romper secretos MFA ya enrolados; al re-enrolar se guarda como v2.
func EncryptSecret(keyMaterial, plain string) (string, error) {
	key := sha256.Sum256([]byte("expense-reconciler-mfa-v2:" + keyMaterial))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", err
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, g.NonceSize())
	mustRand(nonce)
	return "v2:" + base64.StdEncoding.EncodeToString(g.Seal(nonce, nonce, []byte(plain), nil)), nil
}
func DecryptSecret(keyMaterial, enc string) (string, error) {
	if enc == "" {
		return "", fmt.Errorf("sin secreto")
	}
	material := keyMaterial
	if strings.HasPrefix(enc, "v2:") {
		material = "expense-reconciler-mfa-v2:" + keyMaterial
		enc = strings.TrimPrefix(enc, "v2:")
	}
	key := sha256.Sum256([]byte(material))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", err
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil || len(raw) < g.NonceSize() {
		return "", fmt.Errorf("secreto inválido")
	}
	plain, err := g.Open(nil, raw[:g.NonceSize()], raw[g.NonceSize():], nil)
	return string(plain), err
}
func NewRecoveryCodes() ([]string, []string) {
	codes := []string{}
	hashes := []string{}
	for i := 0; i < 8; i++ {
		// 64 bits por código (antes 40): sigue siendo tecleable y no se
		// adivina en línea con el límite de login fallido.
		b := make([]byte, 8)
		mustRand(b)
		c := strings.ToUpper(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
		codes = append(codes, c)
		hashes = append(hashes, HashToken(c))
	}
	return codes, hashes
}
