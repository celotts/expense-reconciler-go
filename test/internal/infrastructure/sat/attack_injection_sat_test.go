package sat_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	sat "expense-reconciler-go/internal/infrastructure/sat"
)

// Fuerte SSRF: ni la URL inicial privada/metadata ni una redirección a
// otro host se consultan; el CFDI queda sin_verificar (no deducible).
func TestAttackInjectionSATNoConsultaDestinoPrivadoNiRedireccion(t *testing.T) {
	for _, raw := range []string{
		"https://169.254.169.254/latest/meta-data/",
		"https://10.0.0.5/ConsultaCFDIService.svc",
		"https://usuario@consultaqr.facturaelectronica.sat.gob.mx/",
	} {
		res, err := sat.Client{URL: raw}.Verify(context.Background(), "123e4567-e89b-12d3-a456-426614174000", "AAA010101AAA", "DEM010101AAA", 11600)
		if err != nil || res.Status != "sin_verificar" {
			t.Fatalf("%s: %+v %v", raw, res, err)
		}
	}
	var destino *httptest.Server
	destino = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<ConsultaResult><Estado>Vigente</Estado></ConsultaResult>`))
	}))
	defer destino.Close()
	origen := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destino.URL, http.StatusFound)
	}))
	defer origen.Close()
	res, _ := sat.Client{URL: origen.URL}.Verify(context.Background(), "123e4567-e89b-12d3-a456-426614174000", "AAA010101AAA", "DEM010101AAA", 11600)
	if res.Status != "sin_verificar" {
		t.Fatalf("redirección a otro host no debe validar: %+v", res)
	}
}
