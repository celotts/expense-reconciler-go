package middleware

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"

	"expense-reconciler-go/internal/infrastructure/security"
)

type ctxKey string

const claimsKey ctxKey = "claims"
const ipKey ctxKey = "ip"

func IPFrom(ctx context.Context) string                     { v, _ := ctx.Value(ipKey).(string); return v }
func WithIP(ctx context.Context, ip string) context.Context { return context.WithValue(ctx, ipKey, ip) }

// ClientIP devuelve la IP ya resuelta por el servidor (ctx) o, si no hay,
// la del socket. Nunca lee X-Forwarded-For por su cuenta: eso lo decide
// ResolveClientIP solo con TrustProxy, para que un cliente directo no
// falsifique su IP de rate-limit/auditoría.
func ClientIP(r *http.Request) string {
	if ip := IPFrom(r.Context()); ip != "" {
		return ip
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return ip
}

// ResolveClientIP: sin proxy confiable manda el socket. Con TrustProxy se
// toma la primera IP válida de X-Forwarded-For (el proxy propio debe
// sobrescribir el header, no anexar al que mande el cliente).
func ResolveClientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		xff := r.Header.Get("X-Forwarded-For")
		if len(xff) <= 512 {
			for _, part := range strings.Split(xff, ",") {
				if ip := net.ParseIP(strings.TrimSpace(part)); ip != nil {
					return ip.String()
				}
			}
		}
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return ip
}

type Authenticator struct {
	JWT security.JWTManager
	// SessionActive reports whether the access token's session is still
	// alive (not revoked by logout). Nil means signature-only.
	SessionActive func(ctx context.Context, claims *security.Claims) bool
}

func (a Authenticator) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Solo el JWT manda: tenant/rol nunca se leen de headers, query ni body.
		// El esquema Bearer no distingue mayúsculas (RFC 7235); el token sí.
		header := strings.TrimSpace(r.Header.Get("Authorization"))
		if len(header) < 8 || !strings.EqualFold(header[:7], "Bearer ") {
			unauthorized(w)
			return
		}
		token := strings.TrimSpace(header[7:])
		if token == "" || len(token) > 4096 || strings.ContainsAny(token, " \t") {
			unauthorized(w)
			return
		}
		claims, err := a.JWT.Parse(token)
		if err != nil {
			unauthorized(w)
			return
		}
		if h := holderFrom(r.Context()); h != nil {
			// Para que el detector atribuya el evento a la empresa del
			// JWT ya verificado, nunca a datos que mande el cliente.
			h.tenantID, h.actorID, h.actorName, h.role = claims.TenantID, claims.Subject, claims.Name, claims.Role
		}
		if a.SessionActive != nil && !a.SessionActive(r.Context(), claims) {
			unauthorized(w)
			return
		}
		ctx := context.WithValue(r.Context(), claimsKey, claims)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "tu sesión no es válida o expiró, inicia sesión de nuevo"})
}

func ClaimsFrom(ctx context.Context) *security.Claims {
	c, _ := ctx.Value(claimsKey).(*security.Claims)
	return c
}
