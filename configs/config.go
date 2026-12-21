package configs

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Port              string
	DatabaseURL       string
	JWTSecret         string
	FileStorageDir    string
	SeedDemo          bool
	OllamaURL         string
	OllamaModel       string
	AccessTTL         time.Duration
	RefreshTTL        time.Duration
	IdleTimeout       time.Duration
	AbsoluteTTL       time.Duration
	MaxFailedLogin    int
	Lockout           time.Duration
	SATEnabled        bool
	SATURL            string
	MFARequiredRoles  string
	TLSCertFile       string
	TLSKeyFile        string
	ForceHTTPS        bool
	BackupExternalDir string
	// TrustProxy: solo encender detrás de un proxy inverso propio que
	// sobrescriba X-Forwarded-Proto. Si no, cualquiera puede falsificarlo.
	TrustProxy bool
	// AppEnv: solo "local" explícito permite secreto de desarrollo y
	// registro público. La demo sembrada se permite en "local" o
	// "test"; cualquier otro valor (o ausente) es producción.
	AppEnv string
	// AllowPublicRegister: alta pública de empresas. Default: solo local.
	AllowPublicRegister bool
}

func Load() Config {
	c := Config{
		Port:             env("PORT", "8083"),
		DatabaseURL:      env("DATABASE_URL", "postgres://expense:expense@localhost:5436/expense?sslmode=disable"),
		JWTSecret:        env("JWT_SECRET", "dev-secret-cambiar-en-produccion-0123456789"),
		FileStorageDir:   env("FILE_STORAGE_DIR", "./data/files"),
		SeedDemo:         strings.EqualFold(env("SEED_DEMO", "false"), "true"),
		OllamaURL:        strings.TrimRight(env("OLLAMA_URL", "off"), "/"),
		OllamaModel:      env("OLLAMA_MODEL", "qwen3.5:4b"),
		AccessTTL:        time.Duration(envInt("ACCESS_TTL_MINUTES", 15)) * time.Minute,
		RefreshTTL:       time.Duration(envInt("REFRESH_TTL_DAYS", 30)) * 24 * time.Hour,
		IdleTimeout:      time.Duration(envInt("SESSION_IDLE_MINUTES", 15)) * time.Minute,
		AbsoluteTTL:      time.Duration(envInt("SESSION_ABSOLUTE_HOURS", 12)) * time.Hour,
		MaxFailedLogin:   envInt("LOGIN_MAX_FAILED", 5),
		Lockout:          time.Duration(envInt("LOGIN_LOCKOUT_MINUTES", 15)) * time.Minute,
		SATEnabled:       strings.EqualFold(env("SAT_VALIDATION_ENABLED", "false"), "true"),
		SATURL:           env("SAT_VALIDATION_URL", "https://consultaqr.facturaelectronica.sat.gob.mx/ConsultaCFDIService.svc"),
		MFARequiredRoles: env("MFA_REQUIRED_ROLES", ""),
		TLSCertFile:      env("TLS_CERT_FILE", ""), TLSKeyFile: env("TLS_KEY_FILE", ""),
		ForceHTTPS:        strings.EqualFold(env("FORCE_HTTPS", "false"), "true"),
		BackupExternalDir: env("BACKUP_EXTERNAL_DIR", ""),
		TrustProxy:        strings.EqualFold(env("TRUST_PROXY", "false"), "true"),
		AppEnv:            strings.ToLower(strings.TrimSpace(env("APP_ENV", ""))),
		AllowPublicRegister: envBoolDefault("ALLOW_PUBLIC_REGISTER", strings.EqualFold(env("APP_ENV", ""), "local")),
	}
	return c
}

// DefaultJWTSecret es el secreto conocido de desarrollo. Nunca en producción.
const DefaultJWTSecret = "dev-secret-cambiar-en-produccion-0123456789"

// IsLocal: solo con APP_ENV=local explícito. Ausente u otro valor =
// producción a efectos de seguridad (proxy que termina HTTPS, LAN, etc.).
// Solo local permite el secreto de desarrollo y el registro público.
func (c Config) IsLocal() bool {
	return strings.EqualFold(strings.TrimSpace(c.AppEnv), "local")
}

// DemoAllowed: la demo (cuentas y credenciales conocidas) solo puede
// correr en ambiente local o test explícitos. En test sigue exigiendo
// JWT_SECRET fuerte: demo conocida no autoriza secreto conocido.
func (c Config) DemoAllowed() bool {
	v := strings.ToLower(strings.TrimSpace(c.AppEnv))
	return v == "local" || v == "test"
}

// ProductionSignals: hay TLS o HTTPS forzado = se está exponiendo en serio.
func (c Config) ProductionSignals() bool {
	return c.ForceHTTPS || (c.TLSCertFile != "" && c.TLSKeyFile != "")
}

// Validate rechaza arrancar con agujeros conocidos cuando hay señales de
// producción, y valida la URL del SAT (anti-SSRF por configuración).
func (c Config) Validate() error {
	if !c.IsLocal() && (c.JWTSecret == DefaultJWTSecret || len(c.JWTSecret) < 32) {
		return fmt.Errorf("JWT_SECRET es el de desarrollo o demasiado corto; genera uno de 32+ caracteres, o pon APP_ENV=local solo para desarrollo en esta máquina")
	}
	if c.SeedDemo && !c.DemoAllowed() {
		return fmt.Errorf("SEED_DEMO=true fuera de local/test: la demo es una puerta trasera conocida; pon SEED_DEMO=false en producción (APP_ENV=local o APP_ENV=test solo en ambientes de prueba)")
	}
	if c.SATURL != "" {
		u, err := url.Parse(c.SATURL)
		if err != nil || u.Host == "" {
			return fmt.Errorf("SAT_VALIDATION_URL no es una URL válida")
		}
		local := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"
		if u.Scheme != "https" && !local {
			return fmt.Errorf("SAT_VALIDATION_URL debe ser https (solo se permite http en localhost para pruebas)")
		}
	}
	if c.OllamaURL != "" && !strings.EqualFold(c.OllamaURL, "off") {
		u, err := url.Parse(c.OllamaURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("OLLAMA_URL debe ser off o una URL http(s) válida")
		}
	}
	return nil
}
func env(k, d string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return d
}
func envInt(k string, d int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil && v > 0 {
		return v
	}
	return d
}

func envBoolDefault(k string, def bool) bool {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	return strings.EqualFold(v, "true")
}
