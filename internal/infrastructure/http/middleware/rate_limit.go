package middleware

import (
	"encoding/json"
	"net"
	"net/http"
	"sync"
	"time"
)

type RateLimiter struct {
	mu     sync.Mutex
	hits   map[string][]time.Time
	Limit  int
	Window time.Duration
}

func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	return &RateLimiter{hits: map[string][]time.Time{}, Limit: limit, Window: window}
}

func (rl *RateLimiter) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			ip = r.RemoteAddr
		}
		key := ip + " " + r.URL.Path
		now := time.Now()
		rl.mu.Lock()
		// Poda: sin esto el mapa crece sin límite variando IP/ruta (DoS de memoria).
		if len(rl.hits) > 10000 {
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
		var kept []time.Time
		for _, t := range rl.hits[key] {
			if now.Sub(t) < rl.Window {
				kept = append(kept, t)
			}
		}
		if len(kept) >= rl.Limit {
			rl.hits[key] = kept
			rl.mu.Unlock()
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "demasiadas peticiones, espera un momento e intenta de nuevo"})
			return
		}
		rl.hits[key] = append(kept, now)
		rl.mu.Unlock()
		next.ServeHTTP(w, r)
	})
}

// SecurityHeaders sets CSP and friends on every response.
// trustProxy solo debe ser true detrás de un proxy propio que sobrescriba
// X-Forwarded-Proto; si no, el cliente puede falsificarlo.
func SecurityHeaders(next http.Handler, trustProxy ...bool) http.Handler {
	trust := len(trustProxy) > 0 && trustProxy[0]
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data: blob:; connect-src 'self'; frame-src 'self' blob:; object-src 'none'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(self), microphone=(), geolocation=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if r.TLS != nil || (trust && r.Header.Get("X-Forwarded-Proto") == "https") {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		if len(r.URL.Path) >= 4 && r.URL.Path[:4] == "/api" {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}
