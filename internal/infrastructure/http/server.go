package http

import (
	"context"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"expense-reconciler-go/configs"
	appauth "expense-reconciler-go/internal/application/auth"
	"expense-reconciler-go/internal/application/ports"
	apprec "expense-reconciler-go/internal/application/reconciliation"
	"expense-reconciler-go/internal/domain/audit"
	domauth "expense-reconciler-go/internal/domain/auth"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/domain/tenant"
	"expense-reconciler-go/internal/infrastructure/ai"
	"expense-reconciler-go/internal/infrastructure/http/handlers"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
	"expense-reconciler-go/internal/infrastructure/postgres"
	"expense-reconciler-go/internal/infrastructure/sat"
	"expense-reconciler-go/internal/infrastructure/security"
	"expense-reconciler-go/internal/infrastructure/storage"
	"expense-reconciler-go/web"
)

type App struct {
	Config  configs.Config
	Pool    *pgxpool.Pool
	Handler http.Handler

	tenants    tenant.Repository
	users      domauth.Repository
	repo       rec.Repository
	audit      audit.Repository
	authSvc    appauth.Service
	batchSvc   apprec.BatchService
	ingest     apprec.IngestionService
	matching   apprec.MatchingService
	catalogSvc apprec.CatalogService
	periodSvc  apprec.PeriodService
}

func NewApp(cfg configs.Config, pool *pgxpool.Pool) *App {
	tenants := postgres.TenantRepo{Pool: pool}
	userRepo := postgres.UserRepo{Pool: pool}
	sessionRepo := postgres.SessionRepo{Pool: pool}
	users := combinedUserRepo{UserRepo: userRepo, SessionRepo: sessionRepo}
	repo := postgres.ReconciliationRepo{Pool: pool}
	auditRepo := postgres.AuditRepo{Pool: pool}
	jwt := security.JWTManager{Secret: []byte(cfg.JWTSecret), TTL: cfg.AccessTTL}
	store := storage.LocalStorage{Dir: cfg.FileStorageDir}

	app := &App{Config: cfg, Pool: pool, tenants: tenants, users: users, repo: repo, audit: auditRepo}
	auditFn := app.auditLog
	app.authSvc = appauth.Service{
		Tenants: tenants, Users: users, Hasher: security.PasswordHasher{},
		JWT: jwt, RefreshTTL: cfg.RefreshTTL, IdleTimeout: cfg.IdleTimeout, AbsoluteTTL: cfg.AbsoluteTTL, MaxFailedLogin: cfg.MaxFailedLogin, Lockout: cfg.Lockout, Audit: auditFn, MFARequiredRoles: cfg.MFARequiredRoles, MFASecretKey: cfg.JWTSecret,
	}
	var extractor ports.DocumentExtractor = ai.MockExtractor{}
	// "off" es apagado explícito: sin este corte se creaba un extractor
	// apuntando a la URL literal "off".
	if cfg.OllamaURL != "" && !strings.EqualFold(cfg.OllamaURL, "off") {
		extractor = ai.OllamaExtractor{URL: cfg.OllamaURL, Model: cfg.OllamaModel, Fallback: ai.MockExtractor{}}
	}
	app.batchSvc = apprec.BatchService{Repo: repo, Audit: auditFn}
	satClient := sat.Client{URL: cfg.SATURL}
	app.ingest = apprec.IngestionService{Repo: repo, Tenants: tenants, Storage: store, Extractor: extractor, Audit: auditFn, SATEnabled: cfg.SATEnabled, SATVerify: func(ctx context.Context, uuid, issuer, receiver string, total int64) (string, string, error) {
		r, e := satClient.Verify(ctx, uuid, issuer, receiver, total)
		return r.Status, r.Message, e
	}}
	app.matching = apprec.MatchingService{Repo: repo, Audit: auditFn}
	catalogSvc := apprec.CatalogService{Repo: repo, Audit: auditFn, EFOSRequired: cfg.EFOSRequired, EFOSMaxAgeDays: cfg.EFOSMaxAgeDays}
	app.ingest.Catalog = &catalogSvc
	app.catalogSvc = catalogSvc
	app.periodSvc = apprec.PeriodService{Repo: repo, Audit: auditFn}
	app.Handler = app.routes(jwt, store, auditFn)
	return app
}

// combinedUserRepo merges user and session postgres repos.
type combinedUserRepo struct {
	postgres.UserRepo
	postgres.SessionRepo
}

func (a *App) auditLog(ctx context.Context, tenantID, actorID, actorName, action, summary string) {
	// Frontera central de auditoría: ningún resumen con CRLF/controles
	// ni sin tope (nombre de archivo, motivo o emisor importado) forja
	// líneas ni infla la cadena de auditoría.
	err := a.audit.Create(ctx, &audit.Log{
		ID: security.NewID(), TenantID: tenantID, ActorID: actorID,
		ActorName: shared.CleanText(actorName, 120), Action: shared.CleanText(action, 80), Summary: shared.CleanText(summary, 2000), IPAddress: middleware.IPFrom(ctx),
	})
	if err != nil {
		log.Printf("auditoría: %s", shared.SanitizeForLog(err.Error()))
	}
}

func (a *App) Migrate(ctx context.Context) error { return postgres.Migrate(ctx, a.Pool) }

func (a *App) routes(jwt security.JWTManager, store storage.LocalStorage, auditFn apprec.AuditFunc) http.Handler {
	mux := http.NewServeMux()
	authH := handlers.AuthHandler{Service: a.authSvc, Users: a.users, Tenants: a.tenants, Audit: auditFn, RefreshTTL: a.Config.RefreshTTL}
	fundingH := handlers.FundingHandler{Repo: a.repo, Audit: auditFn}
	batchH := handlers.BatchHandler{Service: a.batchSvc}
	docH := handlers.DocumentHandler{Service: a.ingest, Storage: store, Audit: auditFn}
	txnH := handlers.TransactionHandler{Service: a.ingest, Storage: store, Audit: auditFn}
	matchH := handlers.MatchHandler{
		Service: a.matching, Export: apprec.ExportService{Repo: a.repo},
		Audit: a.audit, AuditFn: auditFn,
	}
	actH := handlers.ActivationHandler{Config: a.Config, Auth: authH}
	detector := middleware.NewSecurityDetector(auditFn)
	secH := handlers.SecurityHandler{Detector: detector}
	periodH := handlers.PeriodHandler{Service: a.periodSvc}
	catalogH := handlers.CatalogHandler{Service: a.catalogSvc}
	approvalH := handlers.ApprovalHandler{Service: apprec.ApprovalInboxService{Repo: a.repo}}
	operationH := handlers.OperationHandler{
		Service: apprec.OperationService{Repo: a.repo, Audit: auditFn},
		Decide: func(ctx context.Context, actor apprec.Actor, documentID, reason string, expectedTotalCents *int64) error {
			_, err := docH.DecideApproval(ctx, actor, documentID, handlers.ApprovalDecisionRequest(reason, expectedTotalCents))
			return err
		},
	}
	healthH := handlers.HealthHandler{Ping: func(ctx context.Context) error { return a.Pool.Ping(ctx) }}
	ambiente := "produccion"
	if a.Config.DemoAllowed() {
		ambiente = strings.ToLower(strings.TrimSpace(a.Config.AppEnv))
	}
	pilotH := handlers.PilotHandler{
		Service: apprec.PilotPackageService{
			Repo: a.repo, Storage: store, Audit: postgres.AuditRepo{Pool: a.Pool},
			Users: a.users, Tenants: a.tenants,
			Config: apprec.PilotConfigSummary{
				Ambiente: ambiente, DemoActiva: a.Config.SeedDemo && a.Config.DemoAllowed(),
				SATActivo: a.Config.SATEnabled, HTTPSForzado: a.Config.ForceHTTPS,
				LecturaIAConfigurada: a.Config.OllamaURL != "" && !strings.EqualFold(a.Config.OllamaURL, "off"),
				RespaldoExternoConf:  a.Config.BackupExternalDir != "",
				RegistroPublico:      a.Config.AllowPublicRegister,
				MFARequeridoAlgunRol: strings.TrimSpace(a.Config.MFARequiredRoles) != "",
			},
		},
		Audit: auditFn,
	}

	auth := middleware.Authenticator{JWT: jwt, SessionActive: func(ctx context.Context, claims *security.Claims) bool {
		sess, err := a.users.GetSessionByJTI(ctx, claims.JTI)
		if err != nil || sess.RevokedAt != nil || !time.Now().Before(sess.ExpiresAt) {
			return false
		}
		// La sesión debe ser del mismo tenant/usuario que dice el JWT.
		if sess.TenantID != claims.TenantID || sess.UserID != claims.Subject {
			return false
		}
		// Usuario desactivado o con rol cambiado = sesión muerta al
		// instante, no al expirar el JWT.
		if u, uerr := a.users.GetUserByID(ctx, sess.TenantID, sess.UserID); uerr != nil || !u.Active || u.Role != claims.Role {
			return false
		}
		idle := a.Config.IdleTimeout
		if idle <= 0 {
			idle = 15 * time.Minute
		}
		if time.Since(sess.LastUsedAt) > idle {
			_ = a.users.RevokeSession(ctx, sess.TenantID, sess.UserID, sess.ID)
			return false
		}
		if time.Since(sess.LastUsedAt) > time.Minute {
			_ = a.users.TouchSession(ctx, sess.ID)
		}
		return true
	}}
	// Límite por empresa+usuario ya autenticado: el límite por IP no basta
	// tras NAT/proxy ni contra una cuenta que abusa desde muchas IPs.
	userLimit := middleware.AuthenticatedRateLimiter(600, time.Minute)
	protect := func(roles []string, h http.HandlerFunc) http.Handler {
		var handler http.Handler = h
		if len(roles) > 0 {
			// Cada 403 por rol queda en la auditoría de la empresa del actor.
			handler = middleware.RequireRoleAudited(roles, auditFn)(handler)
		}
		return auth.Handler(userLimit.Handler(handler))
	}
	// Rutas caras (IA, importación, exportación): límite propio más bajo
	// por usuario y, en subidas, concurrencia acotada.
	protectExpensive := func(roles []string, perMinute int, concurrent int, h http.HandlerFunc) http.Handler {
		var handler http.Handler = h
		if concurrent > 0 {
			handler = middleware.ConcurrencyLimit(handler, concurrent)
		}
		handler = middleware.AuthenticatedRateLimiter(perMinute, time.Minute).Handler(handler)
		if len(roles) > 0 {
			handler = middleware.RequireRoleAudited(roles, auditFn)(handler)
		}
		return auth.Handler(userLimit.Handler(handler))
	}
	all := []string{domauth.RoleAdmin, domauth.RoleContador, domauth.RoleDigitalizador, domauth.RoleAprobador, domauth.RoleLectura}
	captura := []string{domauth.RoleAdmin, domauth.RoleContador, domauth.RoleDigitalizador}
	solicita := []string{domauth.RoleAdmin, domauth.RoleContador, domauth.RoleDigitalizador, domauth.RoleAprobador}
	contador := []string{domauth.RoleAdmin, domauth.RoleContador}
	admin := []string{domauth.RoleAdmin}

	loginLimit := middleware.NewRateLimiter(30, time.Minute)
	failedLoginLimit := middleware.NewFailedLoginLimiter()
	mux.Handle("GET /health", healthH)
	inboundH := handlers.InboundHandler{Secret: a.Config.InboundEmailSecret, Service: a.ingest}
	mux.Handle("POST /api/inbound/email", http.HandlerFunc(inboundH.ReceiveEmail))
	mux.Handle("GET /api/reminders/missing-receipts", protect(captura, txnH.MissingReceipts))
	// Config pública mínima para el login: solo dice si la demo está
	// sembrada (SEED_DEMO=true). Sin esto el front prometía credenciales
	// demo aunque el seed estuviera apagado y el acceso no existía.
	mux.Handle("GET /api/public-config", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Credenciales demo SOLO en local/test con SEED_DEMO=true: el
		// front las necesita para rellenar el login y entrar a la
		// empresa demo. Fuera de local/test nunca salen (Validate
		// además impide arrancar con SEED_DEMO=true en producción).
		if a.Config.SeedDemo && a.Config.DemoAllowed() {
			handlers.WriteJSON(w, http.StatusOK, map[string]any{
				"demo_enabled":           true,
				"demo_email":             "admin@demo.local",
				"demo_password":          "Admin123!",
				"demo_operator_email":    "digitalizador@demo.local",
				"demo_operator_password": "Digital123!",
			})
			return
		}
		if a.Config.DemoAllowed() {
			// Local/test sin demo: avisar en el login por qué no hay caja
			// demo, en vez de dejar al usuario entrando a su empresa real.
			handlers.WriteJSON(w, http.StatusOK, map[string]any{
				"demo_enabled": false,
				"demo_hint":    "Demo apagada en este ambiente: pon SEED_DEMO=true y APP_ENV=local o APP_ENV=test en .env, corre make up y luego make demo-reset.",
			})
			return
		}
		handlers.WriteJSON(w, http.StatusOK, map[string]bool{"demo_enabled": false})
	}))
	// Solo fallos: un límite global por IP bloquearía el login legítimo
	// después de un ataque contra otra cuenta desde la misma red.
	mux.Handle("POST /api/auth/login", failedLoginLimit.Handler(http.HandlerFunc(authH.Login)))
	if a.Config.AllowPublicRegister {
		mux.Handle("POST /api/auth/register", loginLimit.Handler(http.HandlerFunc(authH.Register)))
	} else {
		// Fuera de local el alta de empresas la hace el instalador/admin:
		// registro público = spam de tenants y ocupación de RFC ajenos.
		mux.Handle("POST /api/auth/register", loginLimit.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handlers.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "el registro público está cerrado; pide tu empresa al administrador"})
		})))
	}
	mux.Handle("POST /api/auth/refresh", loginLimit.Handler(http.HandlerFunc(authH.Refresh)))
	mux.Handle("POST /api/auth/logout", protect(all, authH.Logout))
	mux.Handle("GET /api/auth/sessions", protect(all, authH.Sessions))
	mux.Handle("DELETE /api/auth/sessions/{id}", protect(all, authH.DeleteSession))
	mux.Handle("GET /api/me", protect(all, authH.Me))
	mux.Handle("PUT /api/me", protect(all, authH.UpdateProfile))
	mux.Handle("GET /api/session-policy", protect(all, func(w http.ResponseWriter, r *http.Request) {
		handlers.WriteJSON(w, http.StatusOK, map[string]int{"idle_minutes": int(a.Config.IdleTimeout.Minutes()), "warn_before_minutes": 1})
	}))
	mux.Handle("PUT /api/company", protect(admin, authH.UpdateCompany))
	mux.Handle("GET /api/admin/activation", protect(admin, actH.Status))
	mux.Handle("POST /api/auth/mfa/enroll", protect(all, actH.MFAEnroll))
	mux.Handle("POST /api/auth/mfa/confirm", protect(all, actH.MFAConfirm))
	mux.Handle("POST /api/auth/mfa/disable", protect(all, actH.MFADisable))
	mux.Handle("GET /api/dashboard", protect(all, fundingH.Dashboard))
	boardH := handlers.BoardHandler{Service: apprec.BoardService{Repo: postgres.ReconciliationRepo{Pool: a.Pool}}}
	mux.Handle("GET /api/board", protect(all, boardH.Board))
	// Operación sin fricción: checklist con estado real para todos;
	// resumen/recordatorios admin+contador (contador prepara, no decide;
	// el servicio repite la barrera); lote seguro solo administrador.
	mux.Handle("GET /api/operation/checklist", protect(all, operationH.Checklist))
	mux.Handle("GET /api/operation/summary", protect(contador, operationH.Summary))
	mux.Handle("POST /api/approvals/batch-approve", protect(admin, operationH.BatchApprove))

	mux.Handle("GET /api/funding-sources", protect(all, fundingH.List))
	mux.Handle("POST /api/funding-sources", protect(admin, fundingH.Create))
	mux.Handle("PUT /api/funding-sources/{id}", protect(admin, fundingH.Update))

	mux.Handle("GET /api/batches", protect(all, batchH.List))
	mux.Handle("POST /api/batches", protect(contador, batchH.Create))
	mux.Handle("GET /api/batches/{id}", protect(all, batchH.Get))
	mux.Handle("POST /api/batches/{id}/close", protect(contador, batchH.Close))
	mux.Handle("POST /api/batches/{id}/reopen", protect(contador, batchH.Reopen))
	mux.Handle("POST /api/batches/{id}/complementary", protect(contador, batchH.Complementary))
	mux.Handle("GET /api/batches/{id}/bank-reconciliation", protect(all, batchH.BankReconciliation))

	mux.Handle("GET /api/documents", protect(all, docH.List))
	mux.Handle("POST /api/documents/manual", protect(captura, docH.Manual))
	mux.Handle("POST /api/documents/upload", protectExpensive(captura, 60, 3, docH.Upload))
	mux.Handle("GET /api/documents/{id}", protect(all, docH.Get))
	mux.Handle("PUT /api/documents/{id}", protect(captura, docH.Update))
	mux.Handle("POST /api/documents/{id}/reprocess", protectExpensive(captura, 60, 3, docH.Reprocess))
	// Decisiones de aprobación: solo administrador (responsable de la
	// decisión). Contador/aprobador/digitalizador/lectura reciben 403
	// en español y el intento queda en auditoría (protect audita).
	mux.Handle("GET /api/approvals/pending", protect(admin, approvalH.List))
	mux.Handle("POST /api/documents/{id}/approval", protect(admin, docH.Approval))
	mux.Handle("POST /api/documents/{id}/not-duplicate", protect(solicita, docH.RequestNotDuplicate))
	mux.Handle("POST /api/documents/{id}/not-duplicate/approval", protect(admin, docH.DecideNotDuplicate))
	mux.Handle("POST /api/documents/{id}/verify-sat", protectExpensive(contador, 60, 0, docH.VerifySAT))
	mux.Handle("GET /api/documents/{id}/original", protect(all, docH.Original))
	mux.Handle("GET /api/documents/{id}/preview", protect(all, docH.Preview))

	mux.Handle("GET /api/transactions", protect(all, txnH.List))
	mux.Handle("POST /api/transactions", protect(contador, txnH.Create))
	mux.Handle("POST /api/transactions/import", protectExpensive(contador, 30, 3, txnH.Import))
	mux.Handle("PUT /api/transactions/{id}", protect(contador, txnH.UpdateStatus))
	mux.Handle("GET /api/bank-statements", protect(all, txnH.ListStatements))
	mux.Handle("GET /api/bank-statements/{id}/original", protect(all, txnH.StatementOriginal))
	mux.Handle("GET /api/bank-statements/{id}/transactions", protect(all, txnH.StatementTransactions))

	mux.Handle("GET /api/matches", protect(all, matchH.List))
	mux.Handle("GET /api/matches/suggestions", protect(all, matchH.Suggestions))
	mux.Handle("POST /api/matches", protect(contador, matchH.Create))
	mux.Handle("POST /api/matches/auto", protectExpensive(contador, 30, 0, matchH.Auto))
	mux.Handle("DELETE /api/matches/{id}", protect(contador, matchH.Delete))

	// Catálogos de onboarding y lista 69-B: lectura para todos,
	// importar/editar solo administrador (403 auditado para el resto).
	mux.Handle("GET /api/catalogs", protect(all, catalogH.List))
	mux.Handle("POST /api/catalogs", protect(admin, catalogH.Create))
	mux.Handle("PUT /api/catalogs/{id}", protect(admin, catalogH.Update))
	mux.Handle("POST /api/catalogs/import", protectExpensive(admin, 10, 1, catalogH.Import))
	mux.Handle("GET /api/catalogs/template", protect(all, catalogH.Template))
	mux.Handle("GET /api/fiscal/efos", protect(all, catalogH.EFOSStatus))
	mux.Handle("POST /api/fiscal/efos/import", protectExpensive(admin, 5, 1, catalogH.EFOSImport))
	mux.Handle("POST /api/fiscal/efos/refresh", protectExpensive(admin, 5, 1, func(w http.ResponseWriter, r *http.Request) {
		catalogH.EFOSRefresh(w, r, a.Config.EFOSSourceURL)
	}))

	mux.Handle("GET /api/users", protect(admin, authH.ListUsers))
	mux.Handle("POST /api/users", protect(admin, authH.CreateUser))
	mux.Handle("PUT /api/users/{id}", protect(admin, authH.UpdateUser))
	// Revisión de muestra: solo administrador (decisión de Carlos);
	// contador/aprobador/digitalizador/lectura reciben 403 auditado.
	mux.Handle("POST /api/documents/{id}/spot-check", protect(admin, docH.SpotCheck))
	mux.Handle("GET /api/batches/{id}/custody-report", protect(all, docH.CustodyReport))
	mux.Handle("GET /api/audit", protect(contador, matchH.AuditList))
	mux.Handle("GET /api/security-events", protect(contador, secH.List))
	mux.Handle("GET /api/export", protectExpensive(contador, 30, 1, matchH.ExportFile))
	// Piloto real: salida completa ZIP + diagnóstico sin secretos +
	// checklist. Solo admin/contador (contador exporta); demás roles 403
	// auditado. Paquete caro: límite bajo y una descarga a la vez.
	mux.Handle("GET /api/pilot/package", protectExpensive(contador, 6, 1, pilotH.Package))
	// Diagnóstico y checklist cargan la empresa completa (load): mismo
	// trato de ruta cara que el paquete, no el límite general de lectura.
	mux.Handle("GET /api/pilot/diagnostics", protectExpensive(contador, 10, 1, pilotH.Diagnostics))
	mux.Handle("GET /api/pilot/checklist", protectExpensive(contador, 10, 1, pilotH.Checklist))

	mux.Handle("GET /api/accounting-periods", protect(all, periodH.List))
	mux.Handle("POST /api/accounting-periods", protect(contador, periodH.Open))
	mux.Handle("POST /api/accounting-periods/annual-close", protect(contador, periodH.AnnualClose))
	mux.Handle("GET /api/accounting-periods/{id}", protect(all, periodH.Report))
	mux.Handle("POST /api/accounting-periods/{id}/review", protect(contador, periodH.Review))
	mux.Handle("POST /api/accounting-periods/{id}/close", protect(contador, periodH.Close))
	mux.Handle("POST /api/accounting-periods/{id}/reopen", protect(contador, periodH.Reopen))
	mux.Handle("POST /api/documents/{id}/reversal", protect(contador, periodH.CreateReversal))
	mux.Handle("GET /api/period-adjustments", protect(all, periodH.ListAdjustments))
	mux.Handle("POST /api/period-adjustments/{id}/approval", protect(admin, periodH.DecideReversal))

	// Static front (embedded web/static), SPA fallback to index.html.
	staticFS, _ := fs.Sub(web.Static, "static")
	fileServer := http.FileServer(http.FS(staticFS))
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			handlers.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "método no permitido"})
			return
		}
		// Sin caché heurística: el front nuevo se ve sin recarga fuerte.
		w.Header().Set("Cache-Control", "no-cache")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			handlers.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "ruta no encontrada"})
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/")
		// Dotfiles nunca se sirven ni caen al SPA: /.env y similares dan
		// 404 aunque algún día entren al embed por error.
		for _, seg := range strings.Split(path, "/") {
			if strings.HasPrefix(seg, ".") && seg != ".well-known" {
				handlers.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "ruta no encontrada"})
				return
			}
		}
		if path == "" {
			path = "index.html"
		}
		if _, err := fs.Stat(staticFS, path); err != nil {
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/index.html"
			fileServer.ServeHTTP(w, r2)
			return
		}
		fileServer.ServeHTTP(w, r)
	}))

	general := middleware.NewRateLimiter(1200, time.Minute)
	withIP := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.Config.ForceHTTPS && r.TLS == nil && !(a.Config.TrustProxy && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")) && r.URL.Path != "/health" {
			// Host lo manda el cliente: sin validar sería redirección
			// abierta/cache envenenada a un dominio ajeno.
			if !validRedirectHost(r.Host) {
				handlers.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "host no válido"})
				return
			}
			http.Redirect(w, r, "https://"+r.Host+r.URL.RequestURI(), http.StatusPermanentRedirect)
			return
		}
		general.Handler(middleware.SameOriginGuard(middleware.JSONBodyLimit(mux), a.Config.TrustProxy)).ServeHTTP(w, r)
	})
	// La IP se resuelve una sola vez, lo más afuera: detector, login,
	// rate-limit y auditoría ven la misma (proxy confiable o socket).
	withClientIP := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := middleware.ResolveClientIP(r, a.Config.TrustProxy)
		middleware.RequestID(middleware.SecurityHeaders(detector.Handler(middleware.Recovery(middleware.MethodNotAllowedJSON(withIP))), a.Config.TrustProxy)).
			ServeHTTP(w, r.WithContext(middleware.WithIP(r.Context(), ip)))
	})
	return withClientIP
}

// validRedirectHost acepta hostname/IP con puerto opcional, sin
// userinfo, espacios ni caracteres de control.
func validRedirectHost(host string) bool {
	if host == "" || len(host) > 255 || strings.ContainsAny(host, " @/\\\r\n\t") {
		return false
	}
	for _, r := range host {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '.' || r == '-' || r == ':' || r == '[' || r == ']' {
			continue
		}
		return false
	}
	return true
}

func (a *App) Server() *http.Server {
	return &http.Server{
		Addr:              ":" + a.Config.Port,
		Handler:           a.Handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       5 * time.Minute,
		WriteTimeout:      10 * time.Minute, // la lectura con IA puede tardar minutos
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    32 << 10,
	}
}

// DisableDemo desactiva las cuentas demo sembradas y revoca sus sesiones.
// Se corre cuando SEED_DEMO=false para que no quede puerta trasera conocida.
func (a *App) DisableDemo(ctx context.Context) (int64, error) {
	ct, err := a.Pool.Exec(ctx, `UPDATE users SET active=false
		WHERE tenant_id IN (SELECT id FROM tenants WHERE rfc='DEM010101AAA')
		  AND lower(email) LIKE '%@demo.local' AND active`)
	if err != nil {
		return 0, err
	}
	_, err = a.Pool.Exec(ctx, `UPDATE sessions SET revoked_at=now()
		WHERE revoked_at IS NULL AND user_id IN (
			SELECT u.id FROM users u JOIN tenants t ON t.id=u.tenant_id
			WHERE t.rfc='DEM010101AAA' AND lower(u.email) LIKE '%@demo.local')`)
	return ct.RowsAffected(), err
}

// SeedDemo creates the demo tenant idempotently (safe to run on every boot).
func (a *App) SeedDemo(ctx context.Context) error {
	// Si un arranque anterior con SEED_DEMO=false desactivó las cuentas
	// demo, reactivarlas: si no, el login demo existe en pantalla pero
	// el acceso rebota por usuario inactivo.
	if _, err := a.Pool.Exec(ctx, `UPDATE users SET active=true
		WHERE tenant_id IN (SELECT id FROM tenants WHERE rfc='DEM010101AAA')
		  AND lower(email) LIKE '%@demo.local' AND NOT active`); err != nil {
		return err
	}
	// Idempotente y reparable: si una siembra anterior quedó a medias
	// (usuarios sin fuentes/lote), se completa lo que falta sin duplicar.
	loc, err := time.LoadLocation("America/Mexico_City")
	if err != nil {
		loc = time.UTC
	}
	now := time.Now().In(loc)
	year, month := now.Year(), int(now.Month())
	day := func(d int) string {
		if d > 28 {
			d = 28
		}
		return fmt.Sprintf("%04d-%02d-%02d", year, month, d)
	}
	t, err := a.tenants.GetByRFC(ctx, "DEM010101AAA")
	if err != nil || t == nil {
		t = &tenant.Tenant{ID: security.NewID(), Name: "Empresa Demo SA de CV", RFC: "DEM010101AAA"}
		if err := a.tenants.Create(ctx, t); err != nil {
			if got, gerr := a.tenants.GetByRFC(ctx, t.RFC); gerr == nil && got != nil {
				t = got
			} else {
				return err
			}
		}
	}
	hasher := security.PasswordHasher{}
	seedUsers := []struct{ name, email, password, role string }{
		{"Admin Demo", "admin@demo.local", "Admin123!", domauth.RoleAdmin},
		{"Contador Demo", "contador@demo.local", "Contador123!", domauth.RoleContador},
		{"Digitalizador Demo", "digitalizador@demo.local", "Digital123!", domauth.RoleDigitalizador},
		{"Aprobador Demo", "aprobador@demo.local", "Aprobador123!", domauth.RoleAprobador},
		{"Lectura Demo", "lectura@demo.local", "Lectura123!", domauth.RoleLectura},
	}
	var adminUser *domauth.User
	for _, su := range seedUsers {
		if existing, err := a.users.GetUserByEmail(ctx, su.email); err == nil && existing != nil {
			if su.role == domauth.RoleAdmin {
				adminUser = existing
			}
			continue
		}
		hash, err := hasher.Hash(su.password)
		if err != nil {
			return err
		}
		u := &domauth.User{ID: security.NewID(), TenantID: t.ID, Name: su.name, Email: su.email, PasswordHash: hash, Role: su.role, Active: true}
		if err := a.users.CreateUser(ctx, u); err != nil {
			return err
		}
		if su.role == domauth.RoleAdmin {
			adminUser = u
		}
	}
	actor := apprec.Actor{ID: adminUser.ID, Name: adminUser.Name, TenantID: t.ID, Role: domauth.RoleAdmin}
	// Catálogos demo idempotentes (mismos que demo-reset): si ya existen
	// no se duplican ni se reactivan los que el admin desactivó. Sin
	// lista 69-B demo: ningún emisor se marca limpio con datos inventados.
	if _, err := a.Pool.Exec(ctx, `INSERT INTO catalog_items(id,tenant_id,kind,code,name,rfc,active) VALUES
		('d0000000-0000-4000-8000-000000000301',$1,'cuenta_contable','601-01','Servicios profesionales','',true),
		('d0000000-0000-4000-8000-000000000302',$1,'cuenta_contable','602-01','Papelería y oficina','',true),
		('d0000000-0000-4000-8000-000000000303',$1,'categoria','servicios','Servicios','',true),
		('d0000000-0000-4000-8000-000000000304',$1,'categoria','oficina','Oficina','',true),
		('d0000000-0000-4000-8000-000000000305',$1,'centro_costo','administracion','Administración','',true),
		('d0000000-0000-4000-8000-000000000306',$1,'proveedor','ABC010101AA1','Proveedor Demo SA de CV','ABC010101AA1',true)
		ON CONFLICT (tenant_id, kind, lower(code)) DO NOTHING`, t.ID); err != nil {
		return err
	}
	fundings, _ := a.repo.ListFunding(ctx, t.ID)
	var banco *rec.FundingSource
	hasCaja := false
	for i := range fundings {
		if fundings[i].Type == "banco" && banco == nil {
			banco = &fundings[i]
		}
		if fundings[i].Type == "caja_chica" {
			hasCaja = true
		}
	}
	if banco == nil {
		banco = &rec.FundingSource{ID: security.NewID(), TenantID: t.ID, Name: "Banco principal", Type: "banco", Bank: "BBVA", Last4: "1234", Currency: "MXN", OpeningBalanceCents: 5000000, Active: true}
		if err := a.repo.CreateFunding(ctx, banco); err != nil {
			return err
		}
	}
	if !hasCaja {
		caja := &rec.FundingSource{ID: security.NewID(), TenantID: t.ID, Name: "Caja chica oficina", Type: "caja_chica", Currency: "MXN", OpeningBalanceCents: 500000, FixedFundCents: 500000, Active: true}
		if err := a.repo.CreateFunding(ctx, caja); err != nil {
			return err
		}
	}
	batches, _ := a.repo.ListBatches(ctx, t.ID)
	if len(batches) > 0 {
		return nil
	}
	batch, err := a.batchSvc.Create(ctx, actor, banco.ID, year, month, 0, nil, false)
	if err != nil {
		return err
	}
	mkDoc := func(d *rec.Document) (*rec.Document, error) {
		d.BatchID = batch.ID
		return a.ingest.CreateManual(ctx, actor, d)
	}
	d1Date, d2Date, d3Date := day(5), day(8), day(10)
	// Fixture demo local: CFDI tipo I vigente de ejemplo para probar el
	// flujo completo. No es una verificación SAT real.
	docCFDI, err := mkDoc(&rec.Document{
		Kind: "cfdi", Origin: "cfdi", IssuerRFC: "ABC010101AA1", IssuerName: "Proveedor Demo SA de CV",
		ReceiverRFC: t.RFC, Folio: "A123", UUID: "12345678-1234-1234-1234-1234567890AB",
		IssuedAt: &d1Date, SubtotalCents: 100000, TaxCents: 16000, IVACents: 16000, IEPSCents: 0, TotalCents: 116000,
		Currency: "MXN", Category: "Servicios", Description: "Servicio de consultoría",
		PaymentForm: "03", PaymentMethod: "PUE", CFDIUse: "G03", CFDIStatus: "vigente", CFDIType: "I",
		SATMessage:           "Dato demo local: vigencia de ejemplo, sin consulta real al SAT.",
		ExtractionProvenance: "demo_local", ExtractionRawSnapshot: "subtotal=100000 iva=16000 ieps=0 total=116000 uuid=12345678-1234-1234-1234-1234567890AB folio=A123 (centavos, fixture demo)",
		AccountingAccount: "601-01", CostCenter: "Administración", ResponsibleName: "Admin Demo",
	})
	if err != nil {
		return err
	}
	docManual, err := mkDoc(&rec.Document{
		Kind: "manual", IssuerRFC: "XYZ020202BB2", IssuerName: "Papelería Demo",
		ReceiverRFC: t.RFC, Folio: "F-88", IssuedAt: &d2Date,
		SubtotalCents: 50000, TaxCents: 8000, TotalCents: 58000,
		Currency: "MXN", Category: "Oficina", Description: "Material de oficina",
		AccountingAccount: "602-01", CostCenter: "Administración", ResponsibleName: "Digitalizador Demo",
	})
	if err != nil {
		return err
	}
	// pendiente por conciliar
	if _, err := mkDoc(&rec.Document{
		Kind: "ticket", IssuerRFC: "GAS030303CC3", IssuerName: "Gasolinera Demo",
		Folio: "T-501", IssuedAt: &d3Date, SubtotalCents: 21552, TaxCents: 3448, TotalCents: 25000,
		Currency: "MXN", Category: "Combustible", Description: "Gasolina vehículo de reparto",
	}); err != nil {
		return err
	}
	// duplicado por contenido (mismo emisor/folio/total/fecha que docManual)
	if _, err := mkDoc(&rec.Document{
		Kind: "manual", IssuerRFC: "XYZ020202BB2", IssuerName: "Papelería Demo",
		ReceiverRFC: t.RFC, Folio: "F-88", IssuedAt: &d2Date,
		SubtotalCents: 50000, TaxCents: 8000, TotalCents: 58000,
		Currency: "MXN", Category: "Oficina", Description: "Material de oficina (copia)",
	}); err != nil {
		return err
	}
	// requiere revisión: la aritmética no cuadra
	if _, err := mkDoc(&rec.Document{
		Kind: "ticket", IssuerRFC: "RES040404DD4", IssuerName: "Restaurante Demo",
		Folio: "R-9", IssuedAt: &d3Date, SubtotalCents: 10000, TaxCents: 1600, TotalCents: 15000,
		Currency: "MXN", Category: "Alimentos", Description: "Comida de trabajo (revisar total)",
	}); err != nil {
		return err
	}
	mkTxn := func(date, desc, ref string, amount int64) (*rec.BankTransaction, error) {
		return a.ingest.CreateTransaction(ctx, actor, &rec.BankTransaction{
			BatchID: batch.ID, TxnDate: date, Description: desc, Reference: ref, AmountCents: amount,
		})
	}
	txn1, err := mkTxn(day(6), "PAGO PROVEEDOR DEMO A123", "REF-001", -116000)
	if err != nil {
		return err
	}
	txn2, err := mkTxn(day(9), "COMPRA PAPELERIA DEMO", "REF-002", -58000)
	if err != nil {
		return err
	}
	if _, err := mkTxn(day(11), "CARGO GASOLINERA", "REF-003", -25000); err != nil {
		return err
	}
	if _, err := mkTxn(day(12), "CARGO NO IDENTIFICADO", "REF-004", -99900); err != nil {
		return err
	}
	if _, err := a.matching.Manual(ctx, actor, []string{docCFDI.ID}, txn1.ID); err != nil {
		return err
	}
	if _, err := a.matching.Manual(ctx, actor, []string{docManual.ID}, txn2.ID); err != nil {
		return err
	}
	a.auditLog(ctx, t.ID, actor.ID, actor.Name, "demo_sembrado", "Se creó la empresa demo con usuarios, fuentes, un lote del periodo actual, comprobantes y movimientos de ejemplo.")
	return nil
}
