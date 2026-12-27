package middleware

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// maxRateKeys acota la memoria de los limitadores en memoria.
const maxRateKeys = 20000

type RateLimiter struct {
	mu        sync.Mutex
	hits      map[string][]time.Time
	lastPrune time.Time
	Limit     int
	Window    time.Duration
	// KeyFunc permite limitar por usuario/empresa ya autenticado; nil =
	// por IP + ruta normalizada.
	KeyFunc func(r *http.Request) string
}

// coleccionesConID: el segmento siguiente es un id de recurso aunque sea
// corto ("abc123"): rotarlo no debe abrir un cubo nuevo por enumeración.
var coleccionesConID = map[string]bool{
	"documents": true, "batches": true, "transactions": true,
	"matches": true, "funding-sources": true, "accounting-periods": true,
	"period-adjustments": true, "bank-statements": true, "catalogs": true,
	"users": true, "sessions": true,
}

// NormalizeRatePath colapsa ids variables (UUID, números, segmentos
// largos, id tras colección conocida y segmentos tipo id con dígitos)
// para que rotar el id en la ruta no abra un cubo nuevo de rate-limit
// por cada recurso enumerado. Las palabras de ruta legítimas (sin
// dígitos: "bank-reconciliation", "approval") quedan intactas.
func NormalizeRatePath(path string) string {
	parts := strings.Split(path, "/")
	for i, p := range parts {
		if len(p) > 24 || isAllDigits(p) || (i > 0 && coleccionesConID[parts[i-1]] && p != "") || pareceID(p) {
			parts[i] = "{id}"
		}
	}
	out := strings.Join(parts, "/")
	if len(out) > 200 {
		out = out[:200]
	}
	return out
}

// pareceID: segmento de 8+ caracteres con al menos un dígito y solo
// letras/dígitos/guiones (id corto inventado para enumerar). Una palabra
// de ruta con dígito y esa forma no existe en esta API.
func pareceID(s string) bool {
	if len(s) < 8 {
		return false
	}
	hasDigit := false
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9':
			hasDigit = true
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '-' || c == '_':
		default:
			return false
		}
	}
	return hasDigit
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// AuthenticatedRateLimiter limita por empresa+usuario del JWT (nunca de
// datos del cliente) + ruta normalizada. Debe ir después de Authenticator.
func AuthenticatedRateLimiter(limit int, window time.Duration) *RateLimiter {
	rl := NewRateLimiter(limit, window)
	rl.KeyFunc = func(r *http.Request) string {
		c := ClaimsFrom(r.Context())
		if c == nil {
			return "sin-sesion " + ClientIP(r) + " " + NormalizeRatePath(r.URL.Path)
		}
		return c.TenantID + ":" + c.Subject + " " + r.Method + " " + NormalizeRatePath(r.URL.Path)
	}
	return rl
}

func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	return &RateLimiter{hits: map[string][]time.Time{}, Limit: limit, Window: window}
}

func (rl *RateLimiter) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := ""
		if rl.KeyFunc != nil {
			key = rl.KeyFunc(r)
		} else {
			key = ClientIP(r) + " " + r.Method + " " + NormalizeRatePath(r.URL.Path)
		}
		if len(key) > 300 {
			key = key[:300]
		}
		now := time.Now()
		rl.mu.Lock()
		// Poda acotada en frecuencia: sin esto el mapa crece sin límite
		// variando IP/ruta (DoS de memoria), pero podar en cada petición
		// con el mapa lleno convierte la poda en DoS de CPU bajo el mutex.
		if len(rl.hits) > 10000 && now.Sub(rl.lastPrune) > 10*time.Second {
			rl.lastPrune = now
			for k, ts := range rl.hits {
				alive := ts[:0]
				for _, t := range ts {
					if now.Sub(t) < rl.Window {
						alive = append(alive, t)
					}
				}
				if len(alive) == 0 {
					delete(rl.hits, k)
				} else {
					rl.hits[k] = alive
				}
			}
		}
		// Tope duro de claves: variando IP/ruta/cuenta el mapa no crece sin
		// límite (DoS de memoria). Al llegar, se podan vencidas y si aun así
		// está lleno, una clave nueva recibe 429 (cerrado) en vez de memoria.
		if _, exists := rl.hits[key]; !exists && len(rl.hits) >= maxRateKeys {
			for k, ts := range rl.hits {
				alive := ts[:0]
				for _, t := range ts {
					if now.Sub(t) < rl.Window {
						alive = append(alive, t)
					}
				}
				if len(alive) == 0 {
					delete(rl.hits, k)
				} else {
					rl.hits[k] = alive
				}
			}
			if len(rl.hits) >= maxRateKeys {
				rl.mu.Unlock()
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.Header().Set("Retry-After", "60")
				w.WriteHeader(http.StatusTooManyRequests)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "demasiadas peticiones, espera un momento e intenta de nuevo"})
				return
			}
		}
		var kept []time.Time
		for _, t := range rl.hits[key] {
			if now.Sub(t) < rl.Window {
				kept = append(kept, t)
			}
		}
		if rl.Limit > 0 && len(kept) >= rl.Limit {
			rl.hits[key] = kept
			retry := int((rl.Window - now.Sub(kept[0])).Round(time.Second).Seconds())
			if retry < 1 {
				retry = 1
			}
			rl.mu.Unlock()
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Retry-After", strconv.Itoa(retry))
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "demasiadas peticiones, espera un momento e intenta de nuevo"})
			return
		}
		rl.hits[key] = append(kept, now)
		rl.mu.Unlock()
		next.ServeHTTP(w, r)
	})
}

// FailedLoginLimiter frena fuerza bruta contando solo intentos fallidos:
// por cuenta+IP (5) y por IP (20) en 5 minutos. El bloqueo por cuenta de
// la BD no cubre correos inexistentes, y un límite global por IP/ruta
// bloquearía al usuario legítimo tras el ataque. Con esta separación, 10
// intentos contra un correo falso dan 429 desde el sexto y otra cuenta
// legítima desde la misma IP todavía puede entrar.
type FailedLoginLimiter struct {
	mu           sync.Mutex
	failures     map[string][]time.Time
	lastPrune    time.Time
	AccountLimit int
	// AccountGlobalLimit: fallos contra la misma cuenta desde cualquier
	// IP (ataque distribuido). Más alto que AccountLimit para no facilitar
	// bloquear a la víctima, pero acota la fuerza bruta repartida.
	AccountGlobalLimit int
	IPLimit            int
	Window             time.Duration
	Now                func() time.Time
}

func NewFailedLoginLimiter() *FailedLoginLimiter {
	return &FailedLoginLimiter{
		failures:           map[string][]time.Time{},
		AccountLimit:       5,
		AccountGlobalLimit: 20,
		IPLimit:            20,
		Window:             5 * time.Minute,
		Now:                time.Now,
	}
}

func (rl *FailedLoginLimiter) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := ClientIP(r)
		accountKey, accountGlobalKey := "", ""
		if email := loginEmail(r); email != "" {
			sum := sha256.Sum256([]byte(email))
			accountKey = "cuenta:" + ip + ":" + hex.EncodeToString(sum[:])
			accountGlobalKey = "cuenta-global:" + hex.EncodeToString(sum[:])
		}
		ipKey := "ip:" + ip
		now := rl.now()

		rl.mu.Lock()
		rl.pruneLocked(now)
		// Tope duro de claves igual que RateLimiter: rotar correos/IPs no
		// debe llenar la memoria; lleno de claves vivas = 429 cerrado.
		if _, exists := rl.failures[ipKey]; !exists && len(rl.failures) >= maxRateKeys {
			for key := range rl.failures {
				rl.keptLocked(key, now)
			}
			if len(rl.failures) >= maxRateKeys {
				rl.mu.Unlock()
				writeTooManyLogins(w, time.Minute)
				return
			}
		}
		if retry, blocked := rl.blockedLocked(accountKey, rl.AccountLimit, now); blocked {
			rl.mu.Unlock()
			writeTooManyLogins(w, retry)
			return
		}
		if retry, blocked := rl.blockedLocked(accountGlobalKey, rl.AccountGlobalLimit, now); blocked {
			rl.mu.Unlock()
			writeTooManyLogins(w, retry)
			return
		}
		if retry, blocked := rl.blockedLocked(ipKey, rl.IPLimit, now); blocked {
			rl.mu.Unlock()
			writeTooManyLogins(w, retry)
			return
		}
		// Reserva provisional: intentos concurrentes cuentan desde ya, no
		// solo cuando bcrypt termina y responde 401.
		if accountKey != "" {
			rl.failures[accountKey] = append(rl.failures[accountKey], now)
			rl.failures[accountGlobalKey] = append(rl.failures[accountGlobalKey], now)
		}
		rl.failures[ipKey] = append(rl.failures[ipKey], now)
		rl.mu.Unlock()

		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)

		rl.mu.Lock()
		defer rl.mu.Unlock()
		switch {
		case sw.status == http.StatusUnauthorized:
			// La reserva queda como fallo confirmado.
		case sw.status >= 200 && sw.status < 300:
			if accountKey != "" {
				delete(rl.failures, accountKey)
				delete(rl.failures, accountGlobalKey)
			}
			rl.removeLocked(ipKey, now)
		default:
			if accountKey != "" {
				rl.removeLocked(accountKey, now)
				rl.removeLocked(accountGlobalKey, now)
			}
			rl.removeLocked(ipKey, now)
		}
	})
}

func (rl *FailedLoginLimiter) now() time.Time {
	if rl.Now != nil {
		return rl.Now()
	}
	return time.Now()
}

func (rl *FailedLoginLimiter) window() time.Duration {
	if rl.Window > 0 {
		return rl.Window
	}
	return 5 * time.Minute
}

func (rl *FailedLoginLimiter) blockedLocked(key string, limit int, now time.Time) (time.Duration, bool) {
	if key == "" || limit <= 0 {
		return 0, false
	}
	kept := rl.keptLocked(key, now)
	if len(kept) < limit {
		return 0, false
	}
	retry := rl.window() - now.Sub(kept[0])
	if retry < time.Second {
		retry = time.Second
	}
	return retry, true
}

func (rl *FailedLoginLimiter) keptLocked(key string, now time.Time) []time.Time {
	var kept []time.Time
	for _, t := range rl.failures[key] {
		if now.Sub(t) < rl.window() {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(rl.failures, key)
	} else {
		rl.failures[key] = kept
	}
	return kept
}

func (rl *FailedLoginLimiter) pruneLocked(now time.Time) {
	if len(rl.failures) <= 10000 || now.Sub(rl.lastPrune) <= 10*time.Second {
		return
	}
	rl.lastPrune = now
	for key := range rl.failures {
		rl.keptLocked(key, now)
	}
}

func (rl *FailedLoginLimiter) removeLocked(key string, at time.Time) {
	ts := rl.failures[key]
	for i, t := range ts {
		if t.Equal(at) {
			ts = append(ts[:i], ts[i+1:]...)
			break
		}
	}
	if len(ts) == 0 {
		delete(rl.failures, key)
	} else {
		rl.failures[key] = ts
	}
}

func writeTooManyLogins(w http.ResponseWriter, retry time.Duration) {
	seconds := int(retry.Round(time.Second).Seconds())
	if seconds < 1 {
		seconds = 1
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	w.WriteHeader(http.StatusTooManyRequests)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "demasiados intentos fallidos de inicio de sesión, espera unos minutos e intenta de nuevo"})
}

// loginEmail lee solo el correo para la clave del limitador y restaura el
// cuerpo intacto para el handler. Nunca guarda ni registra la contraseña.
func loginEmail(r *http.Request) string {
	if r.Body == nil {
		return ""
	}
	const maxLoginBody = 64 << 10
	body, err := io.ReadAll(io.LimitReader(r.Body, maxLoginBody+1))
	if err != nil {
		r.Body = io.NopCloser(bytes.NewReader(body))
		return ""
	}
	if len(body) > maxLoginBody {
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), r.Body))
		return ""
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	var req struct {
		Email string `json:"email"`
	}
	if json.Unmarshal(body, &req) != nil {
		return ""
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if len(email) > 254 || !strings.Contains(email, "@") {
		return ""
	}
	return email
}

// SecurityHeaders sets CSP and friends on every response.
// trustProxy solo debe ser true detrás de un proxy propio que sobrescriba
// X-Forwarded-Proto; si no, el cliente puede falsificarlo.
func SecurityHeaders(next http.Handler, trustProxy ...bool) http.Handler {
	trust := len(trustProxy) > 0 && trustProxy[0]
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		// script-src sin unsafe-inline/eval: un XSS inyectado no ejecuta.
		// style conserva unsafe-inline (estilos inline del front); img/frame
		// blob: es el visor del original. upgrade-insecure-requests solo
		// bajo HTTPS real: en http://localhost rompería la demo local.
		csp := "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data: blob:; media-src 'self' blob:; connect-src 'self'; frame-src 'self' blob:; worker-src 'self' blob:; manifest-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'"
		isHTTPS := r.TLS != nil || (trust && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"))
		if isHTTPS {
			csp += "; upgrade-insecure-requests"
		}
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(self), microphone=(), geolocation=(), payment=(), usb=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("X-Permitted-Cross-Domain-Policies", "none")
		if isHTTPS {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		if len(r.URL.Path) >= 4 && r.URL.Path[:4] == "/api" {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}
