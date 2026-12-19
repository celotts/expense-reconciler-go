package middleware

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// SecurityEvent es un evento de seguridad detectado en la API. Nunca trae
// cuerpo, query cruda, token, contraseña ni secretos: solo tipo, severidad,
// ruta normalizada, estado HTTP e IP. El patrón sospechoso se nombra, no se
// copia el valor que lo disparó.
type SecurityEvent struct {
	Type      string    `json:"type"`
	Severity  string    `json:"severity"` // alta | media | baja
	Message   string    `json:"message"`
	Method    string    `json:"method"`
	Path      string    `json:"path"`
	Status    int       `json:"status"`
	IP        string    `json:"ip,omitempty"`
	TenantID  string    `json:"tenant_id,omitempty"`
	ActorName string    `json:"actor_name,omitempty"`
	Count     int       `json:"count"`
	CreatedAt time.Time `json:"created_at"`
	LastAt    time.Time `json:"last_at"`
}

type securityHolder struct {
	tenantID, actorID, actorName, role string
}

const securityHolderKey ctxKey = "security_holder"

func holderFrom(ctx context.Context) *securityHolder {
	h, _ := ctx.Value(securityHolderKey).(*securityHolder)
	return h
}

// SecurityDetector observa respuestas de la API y clasifica señales de
// ataque sin bloquear por sí mismo: el bloqueo ya lo hacen auth, RBAC,
// validación y rate limit. Esto detecta, registra y alerta local.
// Memoria acotada: anillo de Max eventos y deduplicación por ventana,
// para que un ataque no llene disco ni memoria con registros repetidos.
type SecurityDetector struct {
	mu     sync.Mutex
	events []SecurityEvent
	Max    int
	Audit  func(ctx context.Context, tenantID, actorID, actorName, action, summary string)
	Logf   func(format string, args ...any)
	Now    func() time.Time
}

func NewSecurityDetector(audit func(ctx context.Context, tenantID, actorID, actorName, action, summary string)) *SecurityDetector {
	return &SecurityDetector{Max: 300, Audit: audit}
}

func (d *SecurityDetector) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// statusWriter es el único envoltorio de estado del paquete: lo comparten
// el detector de seguridad y el limitador de login fallido.
type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusWriter) WriteHeader(status int) {
	if w.wrote {
		return
	}
	w.wrote = true
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (d *SecurityDetector) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		holder := &securityHolder{}
		ctx := context.WithValue(r.Context(), securityHolderKey, holder)
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r.WithContext(ctx))
		d.observe(r, sw.status, holder)
	})
}

type eventSpec struct{ typ, severity, message string }

var resourceIDPath = regexp.MustCompile(`^/api/(documents|batches|transactions|matches|funding-sources|accounting-periods|period-adjustments|auth/sessions)/[^/]+`)

var sqliPatterns = []string{
	"' or ", "\" or ", " or 1=1", "union select", "drop table", "delete from",
	"insert into", "information_schema", ";--", "/*", "xp_cmdshell", "sleep(", "benchmark(",
}

var xssPatterns = []string{
	"<script", "javascript:", "onerror=", "onload=", "<svg", "<iframe", "document.cookie",
}

var traversalPatterns = []string{"../", "..\\", ".env", "/etc/passwd"}

func patternSpecs(r *http.Request) []eventSpec {
	raw := r.URL.Path
	if r.URL.RawQuery != "" {
		raw += "?" + r.URL.RawQuery
	}
	if len(raw) > 2048 {
		raw = raw[:2048]
	}
	decoded := raw
	for i := 0; i < 2; i++ {
		if u, err := url.QueryUnescape(decoded); err == nil {
			decoded = u
		}
	}
	low := strings.ToLower(decoded)
	var out []eventSpec
	for _, p := range sqliPatterns {
		if strings.Contains(low, p) {
			out = append(out, eventSpec{"patron_inyeccion_sql", "alta", "Se detectó un patrón parecido a inyección SQL en la petición; no se ejecutó como SQL y queda registrado para revisión."})
			break
		}
	}
	for _, p := range xssPatterns {
		if strings.Contains(low, p) {
			out = append(out, eventSpec{"patron_xss", "alta", "Se detectó un patrón parecido a XSS en la petición; la respuesta lo trata como texto y queda registrado para revisión."})
			break
		}
	}
	for _, p := range traversalPatterns {
		if strings.Contains(low, p) {
			out = append(out, eventSpec{"patron_ruta_prohibida", "alta", "Se detectó un intento de salir de la ruta permitida o leer archivos de configuración; fue rechazado o no encontrado."})
			break
		}
	}
	return out
}

func statusSpec(r *http.Request, status int) *eventSpec {
	path := r.URL.Path
	isUpload := strings.Contains(path, "/upload") || strings.Contains(path, "/import")
	switch {
	case status == http.StatusTooManyRequests:
		return &eventSpec{"limite_peticiones", "alta", "Se alcanzó el límite de peticiones y la API respondió 429; puede ser fuerza bruta o abuso."}
	case path == "/api/auth/login" && status == http.StatusUnauthorized:
		return &eventSpec{"login_fallido", "media", "Intento de inicio de sesión fallido."}
	case path == "/api/auth/refresh" && status == http.StatusUnauthorized:
		return &eventSpec{"sesion_invalida", "media", "Se intentó renovar una sesión inválida, vencida o ya rotada."}
	case status == http.StatusUnauthorized && strings.HasPrefix(path, "/api/"):
		if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
			return &eventSpec{"token_invalido", "alta", "Se presentó un token alterado, vencido o de una sesión revocada y fue rechazado."}
		}
		return &eventSpec{"acceso_sin_sesion", "baja", "Se intentó entrar a la API sin sesión."}
	case status == http.StatusForbidden:
		return &eventSpec{"rol_denegado", "media", "Un usuario autenticado intentó una acción sin permiso de su rol y fue rechazado."}
	case status == http.StatusRequestEntityTooLarge:
		return &eventSpec{"payload_enorme", "alta", "Se rechazó una petición o archivo que supera el tamaño permitido."}
	case status == http.StatusUnsupportedMediaType:
		return &eventSpec{"tipo_contenido_rechazado", "media", "Se rechazó una petición con tipo de contenido no permitido."}
	case isUpload && status >= 400:
		return &eventSpec{"archivo_rechazado", "media", "Se rechazó una subida o importación de archivo por formato, tamaño o contenido no válido."}
	case status == http.StatusBadRequest && strings.HasPrefix(path, "/api/"):
		return &eventSpec{"payload_malformado", "media", "Se rechazó una petición mal formada, con campos no permitidos o tipos incorrectos."}
	case status == http.StatusNotFound && resourceIDPath.MatchString(path):
		return &eventSpec{"posible_idor", "media", "Se pidió un recurso que no existe o es de otra empresa; la API respondió 404 genérico sin revelar cuál."}
	case status == http.StatusMethodNotAllowed:
		return &eventSpec{"metodo_no_permitido", "baja", "Se usó un método HTTP no permitido para la ruta."}
	case status >= 500:
		return &eventSpec{"error_interno", "alta", "La API respondió un error interno; revisar el log del servidor porque puede ser un caso borde o intento de colapso."}
	case r.ContentLength > 10<<20:
		return &eventSpec{"payload_grande", "media", "Llegó una petición inusualmente grande; revisar si era una carga legítima."}
	}
	return nil
}

func normalizePath(path string) string {
	parts := strings.Split(path, "/")
	for i, p := range parts {
		if len(p) > 32 {
			parts[i] = "{id}"
		}
	}
	out := strings.Join(parts, "/")
	if len(out) > 200 {
		out = out[:200]
	}
	return out
}

func (d *SecurityDetector) observe(r *http.Request, status int, holder *securityHolder) {
	if !strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/health" {
		return
	}
	specs := patternSpecs(r)
	if s := statusSpec(r, status); s != nil {
		specs = append(specs, *s)
	}
	for _, spec := range specs {
		d.record(r, status, holder, spec)
	}
}

func (d *SecurityDetector) record(r *http.Request, status int, holder *securityHolder, spec eventSpec) {
	now := d.now()
	path := normalizePath(r.URL.Path)
	ip := ClientIP(r)
	ev := SecurityEvent{
		Type: spec.typ, Severity: spec.severity, Message: spec.message,
		Method: r.Method, Path: path, Status: status, IP: ip,
		TenantID: holder.tenantID, ActorName: holder.actorName,
		Count: 1, CreatedAt: now, LastAt: now,
	}
	d.mu.Lock()
	// Deduplicación: el mismo ataque repetido suma contador en vez de
	// crear miles de registros y llenar disco/log.
	for i := len(d.events) - 1; i >= 0; i-- {
		e := &d.events[i]
		if e.Type == ev.Type && e.Path == ev.Path && e.IP == ev.IP && e.TenantID == ev.TenantID && e.Status == ev.Status && now.Sub(e.LastAt) < 2*time.Minute {
			e.Count++
			e.LastAt = now
			d.mu.Unlock()
			return
		}
	}
	d.events = append(d.events, ev)
	max := d.Max
	if max <= 0 {
		max = 300
	}
	if len(d.events) > max {
		d.events = append([]SecurityEvent{}, d.events[len(d.events)-max:]...)
	}
	d.mu.Unlock()

	// Alerta local estructurada: una línea JSON por evento nuevo.
	line, _ := json.Marshal(map[string]any{
		"event": ev.Type, "severity": ev.Severity, "method": ev.Method,
		"path": ev.Path, "status": ev.Status, "ip": ev.IP,
	})
	logf := d.Logf
	if logf == nil {
		logf = log.Printf
	}
	logf("security_event %s", line)

	// Auditoría persistente solo con empresa conocida y sin duplicar lo
	// que ya auditan login fallido y RBAC.
	if d.Audit != nil && ev.TenantID != "" && ev.Type != "rol_denegado" && ev.Type != "login_fallido" {
		ctx := context.WithValue(context.Background(), ipKey, ip)
		d.Audit(ctx, ev.TenantID, holder.actorID, holder.actorName, "seguridad_"+ev.Type,
			fmt.Sprintf("Seguridad (%s): %s Ruta %s %s, respuesta %d, IP %s.", ev.Severity, ev.Message, ev.Method, ev.Path, ev.Status, ip))
	}
}

// EventsFor devuelve eventos de la empresa; includeUnauth solo para admin,
// porque los intentos sin sesión no pertenecen a ninguna empresa y solo
// traen metadatos (ruta, estado, IP), nunca datos de otra empresa.
func (d *SecurityDetector) EventsFor(tenantID string, includeUnauth bool, limit int) []SecurityEvent {
	if limit <= 0 || limit > 300 {
		limit = 100
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	out := []SecurityEvent{}
	for i := len(d.events) - 1; i >= 0 && len(out) < limit; i-- {
		e := d.events[i]
		if e.TenantID == tenantID || (includeUnauth && e.TenantID == "") {
			out = append(out, e)
		}
	}
	return out
}
