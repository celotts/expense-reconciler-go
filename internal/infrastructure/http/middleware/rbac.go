package middleware

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// RequireRole allows only the listed roles; others get 403 in Spanish.
func RequireRole(roles ...string) func(http.Handler) http.Handler {
	return RequireRoleAudited(roles, nil)
}

// RequireRoleAudited es RequireRole y además deja en la auditoría de la
// empresa del actor cada intento rechazado por rol (quién, rol, método y
// ruta). Sin sesión válida es 401, no 403: primero autenticar, luego rol.
// El audit es el AuditFunc de siempre (escribe y si falla solo loguea), así
// que un rechazo nunca se convierte en 500 ni crea un loop.
func RequireRoleAudited(roles []string, audit func(ctx context.Context, tenantID, actorID, actorName, action, summary string)) func(http.Handler) http.Handler {
	allowed := map[string]bool{}
	for _, r := range roles {
		allowed[r] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c := ClaimsFrom(r.Context())
			if c == nil {
				unauthorized(w)
				return
			}
			if !allowed[c.Role] {
				if audit != nil {
					path := r.URL.Path
					if len(path) > 200 {
						path = path[:200]
					}
					audit(r.Context(), c.TenantID, c.Subject, c.Name, "acceso_denegado",
						fmt.Sprintf("%s (rol %s) intentó %s %s sin permiso y fue rechazado.", c.Name, c.Role, r.Method, path))
				}
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "tu rol no tiene permiso para hacer esto"})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
