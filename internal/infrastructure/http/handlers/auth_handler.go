package handlers

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	appauth "expense-reconciler-go/internal/application/auth"
	domauth "expense-reconciler-go/internal/domain/auth"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/domain/tenant"
	"expense-reconciler-go/internal/infrastructure/http/dto"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
	"expense-reconciler-go/internal/infrastructure/security"
)

type AuthHandler struct {
	Service    appauth.Service
	Users      domauth.Repository
	Tenants    tenant.Repository
	Audit      func(ctx context.Context, tenantID, actorID, actorName, action, summary string)
	RefreshTTL time.Duration
}

const (
	refreshCookieName = "gr_refresh"
	csrfCookieName    = "gr_csrf"
	csrfHeaderName    = "X-CSRF-Token"
)

// setSessionCookies: el refresh nunca viaja en JSON ni queda accesible a
// JavaScript. Va HttpOnly + Secure + SameSite=Strict y solo a /api/auth.
// El CSRF es doble envío: cookie legible + header que un sitio ajeno no
// puede poner; se rota en login, registro y cada refresh.
func (h AuthHandler) setSessionCookies(w http.ResponseWriter, refresh string) {
	ttl := h.RefreshTTL
	if ttl <= 0 {
		ttl = 30 * 24 * time.Hour
	}
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	csrf := base64.RawURLEncoding.EncodeToString(raw)
	http.SetCookie(w, &http.Cookie{
		Name: refreshCookieName, Value: refresh, Path: "/api/auth",
		MaxAge: int(ttl.Seconds()), HttpOnly: true, Secure: true,
		SameSite: http.SameSiteStrictMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name: csrfCookieName, Value: csrf, Path: "/",
		MaxAge: int(ttl.Seconds()), Secure: true,
		SameSite: http.SameSiteStrictMode,
	})
}

func clearSessionCookies(w http.ResponseWriter) {
	for _, c := range []*http.Cookie{
		{Name: refreshCookieName, Path: "/api/auth", HttpOnly: true},
		{Name: csrfCookieName, Path: "/"},
	} {
		c.Value = ""
		c.MaxAge = -1
		c.Secure = true
		c.SameSite = http.SameSiteStrictMode
		http.SetCookie(w, c)
	}
}

// validCSRF exige doble envío y, si el navegador manda Origin/Referer,
// que sea el mismo host. SameSite=Strict ya frena el envío cross-site;
// esto es defensa en profundidad para refresh/logout con cookie.
func validCSRF(r *http.Request) bool {
	cookie, err := r.Cookie(csrfCookieName)
	if err != nil || cookie.Value == "" {
		return false
	}
	header := strings.TrimSpace(r.Header.Get(csrfHeaderName))
	if header == "" || subtle.ConstantTimeCompare([]byte(header), []byte(cookie.Value)) != 1 {
		return false
	}
	// Se revisan TODOS los que vengan: un Origin bueno no debe tapar un
	// Referer de otro host (ni al revés).
	for _, raw := range []string{r.Header.Get("Origin"), r.Header.Get("Referer")} {
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}
	return true
}

func writeCSRFError(w http.ResponseWriter) {
	WriteJSON(w, http.StatusForbidden, map[string]string{"error": "la petición no pasó la protección CSRF; recarga la página e inicia sesión de nuevo"})
}

// claimsOr401: las rutas ya exigen sesión, pero un handler nunca debe
// tronar (panic/500) si por alguna ruta llega sin claims.
func claimsOr401(w http.ResponseWriter, r *http.Request) (*security.Claims, bool) {
	claims := middleware.ClaimsFrom(r.Context())
	if claims == nil {
		WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "tu sesión no es válida o expiró, inicia sesión de nuevo"})
		return nil, false
	}
	return claims, true
}

func (h AuthHandler) authResponse(w http.ResponseWriter, status int, u *domauth.User, t *tenant.Tenant, tokens *appauth.SessionTokens) {
	h.setSessionCookies(w, tokens.RefreshToken)
	WriteJSON(w, status, map[string]any{
		"access_token": tokens.AccessToken,
		"user":         u, "tenant": t,
	})
}

func (h AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	var req dto.LoginRequest
	if !Decode(w, r, &req) {
		return
	}
	u, t, tokens, err := h.Service.LoginMFA(r.Context(), req.Email, req.Password, req.Device, req.MFACode)
	if err != nil {
		WriteError(w, err)
		return
	}
	h.authResponse(w, http.StatusOK, u, t, tokens)
}

func (h AuthHandler) Register(w http.ResponseWriter, r *http.Request) {
	var req dto.RegisterRequest
	if !Decode(w, r, &req) {
		return
	}
	u, t, tokens, err := h.Service.Register(r.Context(), req.CompanyName, req.RFC, req.Name, req.Email, req.Password)
	if err != nil {
		WriteError(w, err)
		return
	}
	h.authResponse(w, http.StatusCreated, u, t, tokens)
}

func (h AuthHandler) Refresh(w http.ResponseWriter, r *http.Request) {
	if !validCSRF(r) {
		writeCSRFError(w)
		return
	}
	cookie, err := r.Cookie(refreshCookieName)
	if err != nil || cookie.Value == "" {
		clearSessionCookies(w)
		WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "tu sesión no es válida o expiró, inicia sesión de nuevo"})
		return
	}
	tokens, err := h.Service.Refresh(r.Context(), cookie.Value)
	if err != nil {
		clearSessionCookies(w)
		WriteError(w, err)
		return
	}
	h.setSessionCookies(w, tokens.RefreshToken)
	WriteJSON(w, http.StatusOK, map[string]string{"access_token": tokens.AccessToken})
}

func (h AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	// Sin sesión es 401; con sesión, el CSRF sigue siendo obligatorio
	// antes de revocar nada.
	claims, ok := claimsOr401(w, r)
	if !ok {
		return
	}
	if !validCSRF(r) {
		writeCSRFError(w)
		return
	}
	if err := h.Users.RevokeByJTI(r.Context(), claims.JTI); err != nil {
		WriteError(w, err)
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), claims.TenantID, claims.Subject, claims.Name, "cierre_sesion", fmt.Sprintf("%s cerró sesión.", claims.Name))
	}
	clearSessionCookies(w)
	WriteJSON(w, http.StatusOK, map[string]string{"status": "ok", "message": "sesión cerrada"})
}

func (h AuthHandler) Sessions(w http.ResponseWriter, r *http.Request) {
	claims, ok := claimsOr401(w, r)
	if !ok {
		return
	}
	p, paginated, ok := parsePage(w, r, map[string]string{"fecha": ""}, "fecha", "desc")
	if !ok {
		return
	}
	sessions, err := h.Users.ListSessions(r.Context(), claims.TenantID, claims.Subject)
	if err != nil {
		WriteError(w, err)
		return
	}
	if paginated {
		items, total := slicePage(sessions, p)
		writePage(w, items, p, total)
		return
	}
	WriteJSON(w, http.StatusOK, sessions)
}

func (h AuthHandler) DeleteSession(w http.ResponseWriter, r *http.Request) {
	claims, ok := claimsOr401(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := h.Users.RevokeSession(r.Context(), claims.TenantID, claims.Subject, id); err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h AuthHandler) Me(w http.ResponseWriter, r *http.Request) {
	claims, ok := claimsOr401(w, r)
	if !ok {
		return
	}
	u, err := h.Users.GetUserByID(r.Context(), claims.TenantID, claims.Subject)
	if err != nil {
		WriteError(w, err)
		return
	}
	t, err := h.Tenants.GetByID(r.Context(), claims.TenantID)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"user": u, "tenant": t})
}

func (h AuthHandler) ListUsers(w http.ResponseWriter, r *http.Request) {
	p, paginated, ok := parsePage(w, r, map[string]string{"nombre": "", "correo": "", "rol": "", "fecha": ""}, "nombre", "asc")
	if !ok {
		return
	}
	if paginated {
		type pager interface {
			ListUsersPage(ctx context.Context, tenantID string, p shared.PageRequest) ([]domauth.User, int64, error)
		}
		repo, isPager := h.Users.(pager)
		if !isPager {
			WriteError(w, shared.Validation("paginación no disponible"))
			return
		}
		users, total, err := repo.ListUsersPage(r.Context(), middleware.TenantID(r.Context()), p)
		if err != nil {
			WriteError(w, err)
			return
		}
		writePage(w, users, p, total)
		return
	}
	users, err := h.Users.ListUsers(r.Context(), middleware.TenantID(r.Context()))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, users)
}

func (h AuthHandler) CreateUser(w http.ResponseWriter, r *http.Request) {
	var req dto.CreateUserRequest
	if !Decode(w, r, &req) {
		return
	}
	actor := middleware.ActorFrom(r.Context())
	u, err := h.Service.CreateUser(r.Context(), actor.TenantID, req.Name, req.Email, req.Password, req.Role)
	if err != nil {
		WriteError(w, err)
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), actor.TenantID, actor.ID, actor.Name, "usuario_creado",
			fmt.Sprintf("%s creó la cuenta de %s (%s) con rol %s.", actor.Name, u.Name, u.Email, u.Role))
	}
	WriteJSON(w, http.StatusCreated, u)
}

// UpdateProfile: Mi perfil (cualquier rol con sesión). Solo el nombre
// propio; el usuario sale del token, nunca del cuerpo.
func (h AuthHandler) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	claims, ok := claimsOr401(w, r)
	if !ok {
		return
	}
	var req dto.ProfileRequest
	if !Decode(w, r, &req) {
		return
	}
	u, err := h.Service.UpdateOwnProfile(r.Context(), claims.TenantID, claims.Subject, req.Name)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"user": u})
}

// UpdateUser: edición del administrador (ruta solo admin; nivel inferior
// recibe 403 en español auditado por protect, también por Postman).
func (h AuthHandler) UpdateUser(w http.ResponseWriter, r *http.Request) {
	claims, ok := claimsOr401(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req dto.UpdateUserRequest
	if !Decode(w, r, &req) {
		return
	}
	u, err := h.Service.AdminUpdateUser(r.Context(), claims.TenantID, claims.Subject, claims.Name, claims.Role, id,
		appauth.UserUpdate{Name: req.Name, Role: req.Role, Active: req.Active})
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, u)
}

// UpdateCompany personaliza nombre y RFC de la empresa (solo admin por ruta).
func (h AuthHandler) UpdateCompany(w http.ResponseWriter, r *http.Request) {
	var req dto.CompanyRequest
	if !Decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.RFC = strings.ToUpper(strings.TrimSpace(req.RFC))
	if req.Name == "" || len(req.Name) > 200 || !rec.ValidRFC(req.RFC) {
		WriteJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "Escribe el nombre de la empresa y un RFC válido de 12 o 13 caracteres."})
		return
	}
	actor := middleware.ActorFrom(r.Context())
	current, _ := h.Tenants.GetByID(r.Context(), actor.TenantID)
	limit := int64(500000)
	if current != nil {
		limit = current.ApprovalLimitCents
	}
	if req.ApprovalLimitCents != nil {
		if *req.ApprovalLimitCents < 0 {
			WriteJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "El límite de aprobación no puede ser negativo. Usa 0 si todo gasto exige aprobación."})
			return
		}
		limit = *req.ApprovalLimitCents
	}
	t := &tenant.Tenant{ID: actor.TenantID, Name: req.Name, RFC: req.RFC, ApprovalLimitCents: limit}
	if err := h.Tenants.Update(r.Context(), t); err != nil {
		WriteError(w, err)
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), actor.TenantID, actor.ID, actor.Name, "empresa_actualizada", fmt.Sprintf("%s personalizó la empresa como %s (%s).", actor.Name, req.Name, req.RFC))
	}
	WriteJSON(w, http.StatusOK, t)
}
