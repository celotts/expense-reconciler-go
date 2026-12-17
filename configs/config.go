package configs

import (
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
	}
	return c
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
