package middleware

import (
	"encoding/json"
	"net/http"
)

// RequireRole allows only the listed roles; others get 403 in Spanish.
func RequireRole(roles ...string) func(http.Handler) http.Handler {
	allowed := map[string]bool{}
	for _, r := range roles {
		allowed[r] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c := ClaimsFrom(r.Context())
			if c == nil || !allowed[c.Role] {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "tu rol no tiene permiso para hacer esto"})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
