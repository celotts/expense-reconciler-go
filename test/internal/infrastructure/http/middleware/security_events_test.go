package middleware_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"expense-reconciler-go/internal/infrastructure/http/middleware"
	"expense-reconciler-go/internal/infrastructure/security"
)

func detectorConLog() (*middleware.SecurityDetector, *[]string, *[]string) {
	logs := &[]string{}
	audits := &[]string{}
	d := middleware.NewSecurityDetector(func(ctx context.Context, tenantID, actorID, actorName, action, summary string) {
		*audits = append(*audits, tenantID+"|"+action+"|"+summary)
	})
	d.Logf = func(format string, args ...any) { *logs = append(*logs, fmt.Sprintf(format, args...)) }
	return d, logs, audits
}

func tipos(events []middleware.SecurityEvent) map[string]middleware.SecurityEvent {
	out := map[string]middleware.SecurityEvent{}
	for _, e := range events {
		out[e.Type] = e
	}
	return out
}

func TestDetectorLoginTokenYLegitimo(t *testing.T) {
	d, logs, _ := detectorConLog()
	h := d.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/board" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/auth/login", nil))
	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	req.Header.Set("Authorization", "Bearer token-alterado-secreto")
	h.ServeHTTP(httptest.NewRecorder(), req)
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/board", nil))

	ev := tipos(d.EventsFor("", true, 100))
	if ev["login_fallido"].Severity != "media" || ev["token_invalido"].Severity != "alta" {
		t.Fatalf("eventos inesperados: %+v", ev)
	}
	if len(ev) != 2 {
		t.Fatalf("lo legítimo no debe generar evento: %+v", ev)
	}
	for _, line := range *logs {
		if strings.Contains(line, "token-alterado-secreto") || !strings.HasPrefix(line, "security_event ") {
			t.Fatalf("log inseguro o no estructurado: %s", line)
		}
	}
}

func TestDetectorIDORPatronesYAuditoriaTenant(t *testing.T) {
	d, _, audits := detectorConLog()
	jwt := security.JWTManager{Secret: []byte("secreto-de-prueba-32-caracteres!!"), TTL: time.Hour}
	token, err := jwt.Issue(security.Claims{Subject: "u1", TenantID: "t1", Role: "admin", Name: "Admin", JTI: "j1"})
	if err != nil {
		t.Fatal(err)
	}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "STRESS") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	h := d.Handler(middleware.Authenticator{JWT: jwt}.Handler(inner))
	for _, path := range []string{
		"/api/documents/STRESS-otra-empresa",
		"/api/documents?search=%27%20OR%201%3D1--",
		"/api/documents?search=%3Cscript%3Ealert(1)%3C/script%3E",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		h.ServeHTTP(httptest.NewRecorder(), req)
	}
	ev := tipos(d.EventsFor("t1", false, 100))
	for _, want := range []string{"posible_idor", "patron_inyeccion_sql", "patron_xss"} {
		if _, ok := ev[want]; !ok {
			t.Fatalf("falta %s en %+v", want, ev)
		}
	}
	if len(d.EventsFor("otra", false, 100)) != 0 {
		t.Fatal("eventos de una empresa no deben verse en otra")
	}
	if len(*audits) == 0 || !strings.Contains(strings.Join(*audits, "\n"), "seguridad_posible_idor") {
		t.Fatalf("auditoría tenant no registrada: %v", *audits)
	}
}

func TestDetectorPayloadUploadRolYRateLimit(t *testing.T) {
	d, _, _ := detectorConLog()
	statuses := map[string]int{
		"/api/documents/manual":    http.StatusBadRequest,
		"/api/documents/upload":    http.StatusRequestEntityTooLarge,
		"/api/transactions/import": http.StatusUnprocessableEntity,
		"/api/users":               http.StatusForbidden,
	}
	h := d.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(statuses[r.URL.Path])
	}))
	for path := range statuses {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, path, nil))
	}
	limiter := middleware.NewRateLimiter(1, time.Minute)
	limited := d.Handler(limiter.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))
	limited.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/board", nil))
	rec := httptest.NewRecorder()
	limited.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/board", nil))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("rate limit debe responder 429, dio %d", rec.Code)
	}
	ev := tipos(d.EventsFor("", true, 100))
	for _, want := range []string{"payload_malformado", "payload_enorme", "archivo_rechazado", "rol_denegado", "limite_peticiones"} {
		if _, ok := ev[want]; !ok {
			t.Fatalf("falta %s en %+v", want, ev)
		}
	}
}

func TestDetectorDeduplicaRepeticiones(t *testing.T) {
	d, logs, _ := detectorConLog()
	h := d.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	for i := 0; i < 10; i++ {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/auth/login", nil))
	}
	ev := d.EventsFor("", true, 100)
	if len(ev) != 1 || ev[0].Count != 10 {
		t.Fatalf("repeticiones deben contar, no inundar: %+v", ev)
	}
	if len(*logs) != 1 {
		t.Fatalf("un solo log por evento deduplicado, hubo %d", len(*logs))
	}
}
