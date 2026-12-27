package security

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"expense-reconciler-go/internal/domain/shared"
)

type Claims struct {
	Subject  string `json:"sub"`
	TenantID string `json:"tenant_id"`
	Role     string `json:"role"`
	Email    string `json:"email"`
	Name     string `json:"name"`
	JTI      string `json:"jti"`
	Exp      int64  `json:"exp"`
	Iat      int64  `json:"iat"`
}

type JWTManager struct {
	Secret []byte
	TTL    time.Duration
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (m JWTManager) Issue(c Claims) (string, error) {
	if len(m.Secret) == 0 || m.TTL <= 0 || m.TTL > 2*time.Hour {
		return "", shared.ErrUnauthorized
	}
	now := time.Now()
	c.Iat = now.Unix()
	c.Exp = now.Add(m.TTL).Unix()
	header := b64([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	unsigned := header + "." + b64(payload)
	mac := hmac.New(sha256.New, m.Secret)
	mac.Write([]byte(unsigned))
	return unsigned + "." + b64(mac.Sum(nil)), nil
}

func (m JWTManager) Parse(token string) (*Claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, shared.ErrUnauthorized
	}
	// El algoritmo se exige, no se negocia: nada de alg=none ni confusión RS/HS.
	headerRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, shared.ErrUnauthorized
	}
	var header struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
	}
	if len(m.Secret) == 0 {
		return nil, shared.ErrUnauthorized
	}
	if err := json.Unmarshal(headerRaw, &header); err != nil || header.Alg != "HS256" || (header.Typ != "" && header.Typ != "JWT") {
		return nil, shared.ErrUnauthorized
	}
	mac := hmac.New(sha256.New, m.Secret)
	mac.Write([]byte(parts[0] + "." + parts[1]))
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(sig, mac.Sum(nil)) {
		return nil, shared.ErrUnauthorized
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, shared.ErrUnauthorized
	}
	var c Claims
	if err := json.Unmarshal(payload, &c); err != nil {
		return nil, shared.ErrUnauthorized
	}
	now := time.Now().Unix()
	if c.Exp == 0 || now >= c.Exp {
		return nil, fmt.Errorf("%w: sesión expirada", shared.ErrUnauthorized)
	}
	// iat obligatorio y vida máxima 2h: un token firmado con exp lejano
	// (error de emisión o secreto filtrado) no vale como acceso eterno.
	if c.Iat <= 0 || c.Iat > now+60 || c.Exp-c.Iat > 2*60*60 || c.Subject == "" || c.TenantID == "" || c.JTI == "" || c.Role == "" {
		return nil, shared.ErrUnauthorized
	}
	return &c, nil
}

// mustRand: si el generador del sistema falla, mejor caer que emitir
// ids/tokens predecibles en ceros.
func mustRand(b []byte) {
	if _, err := rand.Read(b); err != nil {
		panic("sin aleatoriedad segura del sistema")
	}
}

func NewID() string {
	b := make([]byte, 16)
	mustRand(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
func RandomToken() string {
	b := make([]byte, 32)
	mustRand(b)
	return hex.EncodeToString(b)
}
func HashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}
