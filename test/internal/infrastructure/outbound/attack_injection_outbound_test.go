package outbound_test

import (
	"net"
	"testing"

	"expense-reconciler-go/internal/infrastructure/outbound"
)

// Medio/fuerte SSRF: metadata, LAN, loopback, CGNAT, usuario en URL,
// http público y fragmento se rechazan; https público y loopback de
// prueba (solo si se pide) pasan la validación de forma. El rebinding
// por hostname lo corta el marcado fijado a IP pública al conectar.
func TestAttackInjectionValidatePublicURL(t *testing.T) {
	bad := []string{
		"https://169.254.169.254/latest/meta-data/",
		"https://100.100.100.200/",
		"https://10.0.0.5/",
		"https://192.168.1.1/",
		"https://127.0.0.1/",
		"https://[::1]/",
		"https://metadata.google.internal/",
		"https://usuario:clave@consultaqr.facturaelectronica.sat.gob.mx/",
		"https://consultaqr.facturaelectronica.sat.gob.mx/#frag",
		"http://consultaqr.facturaelectronica.sat.gob.mx/",
		"https://localhost/",
		"https://servicio.local/",
		"file:///etc/passwd",
	}
	for _, raw := range bad {
		if _, err := outbound.ValidatePublicURL(raw, true); err == nil {
			t.Fatalf("debió rechazarse: %s", raw)
		}
	}
	if _, err := outbound.ValidatePublicURL("https://consultaqr.facturaelectronica.sat.gob.mx/ConsultaCFDIService.svc", false); err != nil {
		t.Fatalf("https público válido rechazado: %v", err)
	}
	if _, err := outbound.ValidatePublicURL("http://127.0.0.1:1234/", true); err != nil {
		t.Fatalf("loopback de prueba rechazado: %v", err)
	}
	if _, err := outbound.ValidatePublicURL("http://127.0.0.1:1234/", false); err == nil {
		t.Fatal("loopback sin permiso de prueba debió rechazarse")
	}
	for ip, want := range map[string]bool{
		"8.8.8.8": true, "1.1.1.1": true, "10.1.2.3": false,
		"100.64.1.1": false, "169.254.169.254": false, "::1": false,
		"fe80::1": false, "0.0.0.0": false,
	} {
		if got := outbound.IsPublicIP(net.ParseIP(ip)); got != want {
			t.Fatalf("IsPublicIP(%s)=%v, quiero %v", ip, got, want)
		}
	}
}
