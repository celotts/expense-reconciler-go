package handlers

import (
	"expense-reconciler-go/configs"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
	"expense-reconciler-go/internal/infrastructure/security"
	"fmt"
	"net/http"
	"strings"
)

type ActivationHandler struct {
	Config configs.Config
	Auth   AuthHandler
}

func (h ActivationHandler) Status(w http.ResponseWriter, r *http.Request) {
	c := h.Config
	WriteJSON(w, http.StatusOK, map[string]any{"items": []map[string]any{
		{"key": "sat", "name": "Validación SAT pública", "enabled": c.SATEnabled, "switch": "SAT_VALIDATION_ENABLED=true", "missing": "Nada para consultar vigencia; descarga masiva sí requiere credenciales del cliente y queda fuera."},
		{"key": "mfa", "name": "MFA obligatorio por rol", "enabled": c.MFARequiredRoles != "", "switch": "MFA_REQUIRED_ROLES=admin,contador", "missing": "Primero enrolar a cada admin/contador y guardar códigos de recuperación; después encender."},
		{"key": "https", "name": "HTTPS con dominio", "enabled": c.TLSCertFile != "" && c.TLSKeyFile != "", "switch": "TLS_CERT_FILE y TLS_KEY_FILE (+ FORCE_HTTPS=true)", "missing": "Dominio, certificado y servidor público; en local sigue http://localhost:8083."},
		{"key": "backup", "name": "Respaldo externo", "enabled": c.BackupExternalDir != "", "switch": "BACKUP_EXTERNAL_DIR=/ruta/externa", "missing": "Contratar o conectar destino externo y probar restore-test."},
	}})
}
func (h ActivationHandler) MFAEnroll(w http.ResponseWriter, r *http.Request) {
	claims := middleware.ClaimsFrom(r.Context())
	u, err := h.Auth.Users.GetUserByID(r.Context(), claims.TenantID, claims.Subject)
	if err != nil {
		WriteError(w, err)
		return
	}
	secret := security.NewTOTPSecret()
	enc, err := security.EncryptSecret(h.Auth.Service.MFASecretKey, secret)
	if err != nil {
		WriteError(w, err)
		return
	}
	if err := h.Auth.Users.UpdateMFA(r.Context(), u.ID, enc, false, ""); err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]string{"secret": secret, "otpauth_url": fmt.Sprintf("otpauth://totp/GastosReconciler:%s?secret=%s&issuer=GastosReconciler", u.Email, secret), "message": "Guarda el secreto en tu app autenticadora y confirma con el código de 6 dígitos."})
}
func (h ActivationHandler) MFAConfirm(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if !Decode(w, r, &req) {
		return
	}
	claims := middleware.ClaimsFrom(r.Context())
	u, err := h.Auth.Users.GetUserByID(r.Context(), claims.TenantID, claims.Subject)
	if err != nil {
		WriteError(w, err)
		return
	}
	secret, err := security.DecryptSecret(h.Auth.Service.MFASecretKey, u.MFASecretEnc)
	if err != nil || !security.ValidTOTP(secret, req.Code) {
		WriteJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "El código MFA no coincide; revisa la hora del celular e inténtalo otra vez."})
		return
	}
	codes, hashes := security.NewRecoveryCodes()
	if err := h.Auth.Users.UpdateMFA(r.Context(), u.ID, u.MFASecretEnc, true, strings.Join(hashes, ",")); err != nil {
		WriteError(w, err)
		return
	}
	if h.Auth.Audit != nil {
		h.Auth.Audit(r.Context(), claims.TenantID, claims.Subject, claims.Name, "mfa_activado", fmt.Sprintf("%s activó MFA en su cuenta.", claims.Name))
	}
	WriteJSON(w, http.StatusOK, map[string]any{"status": "ok", "recovery_codes": codes, "message": "Guarda estos códigos de recuperación fuera del sistema; no se vuelven a mostrar."})
}
func (h ActivationHandler) MFADisable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if !Decode(w, r, &req) {
		return
	}
	claims := middleware.ClaimsFrom(r.Context())
	u, err := h.Auth.Users.GetUserByID(r.Context(), claims.TenantID, claims.Subject)
	if err != nil {
		WriteError(w, err)
		return
	}
	secret, _ := security.DecryptSecret(h.Auth.Service.MFASecretKey, u.MFASecretEnc)
	if !h.Auth.Service.Hasher.Compare(u.PasswordHash, req.Password) || !security.ValidTOTP(secret, req.Code) {
		WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "Contraseña o código MFA incorrectos."})
		return
	}
	if err := h.Auth.Users.UpdateMFA(r.Context(), u.ID, "", false, ""); err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]string{"status": "ok", "message": "MFA desactivado en tu cuenta."})
}
