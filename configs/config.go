package configs

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Port           string
	DatabaseURL    string
	JWTSecret      string
	FileStorageDir string
	SeedDemo       bool
	OllamaURL      string
	OllamaModel    string
	AccessTTL      time.Duration
	RefreshTTL     time.Duration
	IdleTimeout    time.Duration
	AbsoluteTTL    time.Duration
	MaxFailedLogin int
	Lockout        time.Duration
	SATEnabled     bool
	SATURL         string
	// 69-B/EFOS: sin URL por defecto (no se inventa la fuente). El
	// administrador importa el archivo oficial que descargó, o el
	// operador configura EFOS_69B_SOURCE_URL con la fuente oficial que
	// él verificó y el admin la refresca desde pantalla. Sin lista
	// vigente ningún emisor se marca limpio (fail-closed).
	EFOSSourceURL      string
	EFOSRequired       bool
	EFOSMaxAgeDays     int
	InboundEmailSecret string
	MFARequiredRoles   string
	TLSCertFile        string
	TLSKeyFile         string
	ForceHTTPS         bool
	BackupExternalDir  string
	// TrustProxy: solo encender detrás de un proxy inverso propio que
	// sobrescriba X-Forwarded-Proto y X-Forwarded-For. Si no, cualquiera
	// puede falsificarlos (HTTPS, IP de rate-limit/auditoría).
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
		Port:               env("PORT", "8083"),
		DatabaseURL:        env("DATABASE_URL", "postgres://expense:expense@localhost:5436/expense?sslmode=disable"),
		JWTSecret:          env("JWT_SECRET", "dev-secret-cambiar-en-produccion-0123456789"),
		FileStorageDir:     env("FILE_STORAGE_DIR", "./data/files"),
		SeedDemo:           strings.EqualFold(env("SEED_DEMO", "false"), "true"),
		OllamaURL:          strings.TrimRight(env("OLLAMA_URL", "off"), "/"),
		OllamaModel:        env("OLLAMA_MODEL", "qwen3.5:4b"),
		AccessTTL:          time.Duration(envInt("ACCESS_TTL_MINUTES", 15, 60)) * time.Minute,
		RefreshTTL:         time.Duration(envInt("REFRESH_TTL_DAYS", 30, 90)) * 24 * time.Hour,
		IdleTimeout:        time.Duration(envInt("SESSION_IDLE_MINUTES", 15, 24*60)) * time.Minute,
		AbsoluteTTL:        time.Duration(envInt("SESSION_ABSOLUTE_HOURS", 12, 7*24)) * time.Hour,
		MaxFailedLogin:     envInt("LOGIN_MAX_FAILED", 5, 20),
		Lockout:            time.Duration(envInt("LOGIN_LOCKOUT_MINUTES", 15, 24*60)) * time.Minute,
		SATEnabled:         strings.EqualFold(env("SAT_VALIDATION_ENABLED", "false"), "true"),
		SATURL:             env("SAT_VALIDATION_URL", "https://consultaqr.facturaelectronica.sat.gob.mx/ConsultaCFDIService.svc"),
		EFOSSourceURL:      env("EFOS_69B_SOURCE_URL", ""),
		EFOSRequired:       strings.EqualFold(env("EFOS_69B_REQUIRED", "false"), "true"),
		EFOSMaxAgeDays:     envInt("EFOS_69B_MAX_AGE_DAYS", 35, 365),
		InboundEmailSecret: env("INBOUND_EMAIL_SECRET", ""),
		MFARequiredRoles:   env("MFA_REQUIRED_ROLES", ""),
		TLSCertFile:        env("TLS_CERT_FILE", ""), TLSKeyFile: env("TLS_KEY_FILE", ""),
		ForceHTTPS:          strings.EqualFold(env("FORCE_HTTPS", "false"), "true"),
		BackupExternalDir:   env("BACKUP_EXTERNAL_DIR", ""),
		TrustProxy:          strings.EqualFold(env("TRUST_PROXY", "false"), "true"),
		AppEnv:              strings.ToLower(strings.TrimSpace(env("APP_ENV", ""))),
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

// Validate rechaza arrancar con agujeros conocidos y valida las URLs de
// salida (SAT/Ollama/base) contra SSRF y texto plano por configuración.
// Nota: un hostname público que resuelva a IP privada (DNS rebinding) no
// se puede descartar aquí sin resolver DNS; el cliente HTTP debe acotar
// tiempos/respuesta y la red de salida debe bloquear metadata/LAN ajena.
func (c Config) Validate() error {
	if !c.IsLocal() && (c.JWTSecret == DefaultJWTSecret || len(c.JWTSecret) < 32 || distinctRunes(c.JWTSecret) < 8) {
		return fmt.Errorf("JWT_SECRET es el de desarrollo, demasiado corto o repetitivo; genera uno aleatorio de 32+ caracteres, o pon APP_ENV=local solo para desarrollo en esta máquina")
	}
	if c.SeedDemo && !c.DemoAllowed() {
		return fmt.Errorf("SEED_DEMO=true fuera de local/test: la demo es una puerta trasera conocida; pon SEED_DEMO=false en producción (APP_ENV=local o APP_ENV=test solo en ambientes de prueba)")
	}
	if c.AllowPublicRegister && !c.IsLocal() {
		return fmt.Errorf("ALLOW_PUBLIC_REGISTER=true fuera de local: el alta pública de empresas queda cerrada; quítalo o pon APP_ENV=local solo en desarrollo")
	}
	if c.Port != "" {
		p, err := strconv.Atoi(c.Port)
		if err != nil || p < 1 || p > 65535 {
			return fmt.Errorf("PORT debe ser un número entre 1 y 65535")
		}
	}
	// Cotas de sesión: solo si vienen puestas (Load siempre las pone);
	// un TTL enorme convierte un token robado en acceso casi permanente.
	if c.AccessTTL > time.Hour || c.RefreshTTL > 90*24*time.Hour ||
		c.AbsoluteTTL > 7*24*time.Hour || c.Lockout > 24*time.Hour ||
		(c.IdleTimeout > 0 && c.AbsoluteTTL > 0 && c.IdleTimeout > c.AbsoluteTTL) ||
		c.MaxFailedLogin > 20 {
		return fmt.Errorf("revisa los tiempos de sesión/bloqueo: access<=60m, refresh<=90d, absoluta<=7d, inactividad<=absoluta, LOGIN_MAX_FAILED<=20")
	}
	for _, role := range strings.Split(c.MFARequiredRoles, ",") {
		switch strings.ToLower(strings.TrimSpace(role)) {
		case "", "admin", "contador", "digitalizador", "aprobador", "lectura":
		default:
			return fmt.Errorf("MFA_REQUIRED_ROLES trae un rol no conocido: %s", strings.TrimSpace(role))
		}
	}
	if (c.TLSCertFile == "") != (c.TLSKeyFile == "") {
		return fmt.Errorf("TLS_CERT_FILE y TLS_KEY_FILE van juntos o ninguno")
	}
	if c.ForceHTTPS && c.TLSCertFile == "" && !c.TrustProxy {
		return fmt.Errorf("FORCE_HTTPS=true sin certificado propio exige TRUST_PROXY=true detrás de tu proxy HTTPS; si no, redirige en círculo")
	}
	if c.SATURL != "" {
		u, err := parseOutboundURL(c.SATURL)
		if err != nil {
			return fmt.Errorf("SAT_VALIDATION_URL no es una URL válida sin usuario ni fragmento")
		}
		if isMetadataHost(u.Hostname()) || isPrivateIPLiteral(u.Hostname()) {
			return fmt.Errorf("SAT_VALIDATION_URL apunta a una dirección interna o de metadata; debe ser el servicio público del SAT")
		}
		if u.Scheme != "https" && !isLoopbackHost(u.Hostname()) {
			return fmt.Errorf("SAT_VALIDATION_URL debe ser https (solo se permite http en localhost para pruebas)")
		}
	}
	if c.EFOSSourceURL != "" {
		u, err := parseOutboundURL(c.EFOSSourceURL)
		if err != nil {
			return fmt.Errorf("EFOS_69B_SOURCE_URL no es una URL válida sin usuario ni fragmento")
		}
		if isMetadataHost(u.Hostname()) || isPrivateIPLiteral(u.Hostname()) {
			return fmt.Errorf("EFOS_69B_SOURCE_URL apunta a una dirección interna o de metadata; debe ser la fuente oficial pública que verificaste")
		}
		if u.Scheme != "https" && !isLoopbackHost(u.Hostname()) {
			return fmt.Errorf("EFOS_69B_SOURCE_URL debe ser https (solo se permite http en localhost para pruebas)")
		}
	}
	if c.OllamaURL != "" && !strings.EqualFold(c.OllamaURL, "off") {
		u, err := parseOutboundURL(c.OllamaURL)
		if err != nil {
			return fmt.Errorf("OLLAMA_URL debe ser off o una URL http(s) válida sin usuario ni fragmento")
		}
		if isMetadataHost(u.Hostname()) {
			return fmt.Errorf("OLLAMA_URL apunta a metadata de nube; debe ser tu Ollama local, de LAN o https")
		}
		// Los documentos viajan a Ollama: http solo en loopback/LAN/Docker;
		// un Ollama público por http filtraría comprobantes en texto plano.
		if u.Scheme == "http" && !isLocalOrPrivateHost(u.Hostname()) {
			return fmt.Errorf("OLLAMA_URL pública debe ser https; http solo se permite en localhost, LAN o red Docker")
		}
	}
	if c.DatabaseURL != "" {
		u, err := url.Parse(c.DatabaseURL)
		if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Host == "" || u.Fragment != "" {
			return fmt.Errorf("DATABASE_URL debe ser una URL postgres:// válida")
		}
		sslmode := strings.ToLower(u.Query().Get("sslmode"))
		if !c.IsLocal() && !isLocalOrPrivateHost(u.Hostname()) &&
			sslmode != "require" && sslmode != "verify-ca" && sslmode != "verify-full" {
			return fmt.Errorf("DATABASE_URL pública exige sslmode=require o verify-full; sslmode=disable solo en localhost, LAN o red Docker")
		}
	}
	return nil
}

func distinctRunes(s string) int {
	seen := map[rune]bool{}
	for _, r := range s {
		seen[r] = true
	}
	return len(seen)
}

func parseOutboundURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.Fragment != "" {
		return nil, fmt.Errorf("url inválida")
	}
	return u, nil
}

func isLoopbackHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isPrivateIPLiteral(host string) bool {
	ip := net.ParseIP(strings.TrimSpace(host))
	return ip != nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified())
}

func isLocalOrPrivateHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	switch host {
	case "localhost", "postgres", "ollama", "host.docker.internal", "gateway.docker.internal":
		return true
	}
	if strings.HasSuffix(host, ".local") || !strings.Contains(host, ".") {
		return true // nombre corto de red Docker/LAN, no un host público
	}
	return isPrivateIPLiteral(host)
}

func isMetadataHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	switch host {
	case "169.254.169.254", "100.100.100.200", "fd00:ec2::254", "metadata.google.internal", "metadata":
		return true
	}
	return false
}
func env(k, d string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return d
}

// envInt con tope: un valor absurdo en .env no desborda time.Duration
// ni deja sesiones/bloqueos casi permanentes; se acota al máximo seguro.
func envInt(k string, d, max int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil && v > 0 {
		if v > max {
			return max
		}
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
