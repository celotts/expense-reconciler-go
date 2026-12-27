// Package outbound acota las llamadas HTTP de salida a servicios
// configurados por el operador (SAT, lista 69-B, Ollama). La URL de
// configuración no es dato del usuario, pero un DNS que responde una IP
// pública al validar y una privada al conectar (rebinding), una
// redirección a metadata/LAN o un proxy del entorno convertirían esa
// llamada en SSRF con datos del comprobante. Fail-closed: ante la duda
// no se conecta y el llamador deja el dato sin verificar.
package outbound

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// IsPublicIP: solo unicast global. Privada, loopback, link-local
// (169.254.169.254 de metadata), CGNAT, multicast y no especificada
// quedan fuera.
func IsPublicIP(ip net.IP) bool {
	if ip == nil || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() || !ip.IsGlobalUnicast() {
		return false
	}
	// CGNAT 100.64.0.0/10 no es IsPrivate en Go y ahí vive metadata de
	// algunos proveedores (100.100.100.200).
	if ip4 := ip.To4(); ip4 != nil && ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
		return false
	}
	return true
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isMetadataIP(ip net.IP) bool {
	switch ip.String() {
	case "169.254.169.254", "100.100.100.200", "fd00:ec2::254":
		return true
	}
	return false
}

func isMetadataHost(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "metadata.google.internal", "metadata":
		return true
	}
	return false
}

// ValidatePublicURL exige https sin usuario ni fragmento y, si el host es
// IP literal, que sea pública. allowLoopbackHTTP solo para pruebas
// locales (httptest en 127.0.0.1); en producción el SAT/69-B es https
// público. El hostname se valida de nuevo al conectar (DialContext).
func ValidatePublicURL(raw string, allowLoopbackHTTP bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return nil, fmt.Errorf("url de salida inválida")
	}
	host := u.Hostname()
	if host == "" || isMetadataHost(host) {
		return nil, fmt.Errorf("url de salida inválida")
	}
	if allowLoopbackHTTP && u.Scheme == "http" && isLoopbackHost(host) {
		return u, nil
	}
	if u.Scheme != "https" {
		return nil, fmt.Errorf("url de salida debe ser https")
	}
	if ip := net.ParseIP(host); ip != nil && !IsPublicIP(ip) {
		return nil, fmt.Errorf("url de salida apunta a una dirección no pública")
	}
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".local") {
		return nil, fmt.Errorf("url de salida apunta a una dirección no pública")
	}
	return u, nil
}

// pinnedDialer resuelve el host una sola vez por conexión, exige que
// TODAS las IP sean públicas (una respuesta mixta es rebinding) y marca
// la IP validada: el nombre no se vuelve a resolver entre validar y
// conectar. El TLS sigue verificando el certificado contra el hostname
// de la URL (lo hace el Transport), no contra la IP marcada.
func pinnedDialer(requirePublic bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if ip := net.ParseIP(host); ip != nil {
			if isMetadataIP(ip) || (requirePublic && !IsPublicIP(ip)) {
				return nil, fmt.Errorf("destino no público bloqueado")
			}
			return dialer.DialContext(ctx, network, addr)
		}
		ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("sin direcciones para el destino")
		}
		for _, ip := range ips {
			if isMetadataIP(ip) || (requirePublic && !IsPublicIP(ip)) {
				return nil, fmt.Errorf("destino resuelve a una dirección no pública; bloqueado")
			}
		}
		var lastErr error
		for _, ip := range ips {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		return nil, lastErr
	}
}

// PublicHTTPClient: sin proxy del entorno (un HTTP_PROXY heredado
// saltaría la validación de destino) y con marcado fijado a IP pública.
func PublicHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           pinnedDialer(true),
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          4,
			IdleConnTimeout:       30 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
		},
	}
}

// LocalHTTPClient es para Ollama local/LAN/Docker, donde la IP privada es
// el destino legítimo: se fija la resolución igualmente y no se sigue
// ninguna redirección (una respuesta 307 reenviaría las imágenes del
// comprobante a otro host).
func LocalHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         pinnedDialer(false),
			MaxIdleConns:        4,
			IdleConnTimeout:     30 * time.Second,
			TLSHandshakeTimeout: 10 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return fmt.Errorf("redirección no permitida")
		},
	}
}

// NoRedirect devuelve copia del cliente que no sigue redirecciones.
func NoRedirect(c *http.Client) *http.Client {
	if c == nil {
		return c
	}
	clone := *c
	clone.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return fmt.Errorf("redirección no permitida")
	}
	return &clone
}
