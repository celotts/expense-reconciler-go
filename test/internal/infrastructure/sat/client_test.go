package sat_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	sat "expense-reconciler-go/internal/infrastructure/sat"
)

func TestVerifySimulado(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<ConsultaResult><CodigoEstatus>S - Comprobante obtenido satisfactoriamente.</CodigoEstatus><Estado>Vigente</Estado></ConsultaResult>`))
	}))
	defer srv.Close()
	res, err := sat.Client{URL: srv.URL}.Verify(context.Background(), "123e4567-e89b-12d3-a456-426614174000", "AAA010101AAA", "DEM010101AAA", 11600)
	if err != nil || res.Status != "vigente" {
		t.Fatalf("%+v %v", res, err)
	}
}
func TestVerifyCaidoNoBloquea(t *testing.T) {
	res, _ := sat.Client{URL: "http://127.0.0.1:1"}.Verify(context.Background(), "x", "A", "B", 100)
	if res.Status != "sin_verificar" {
		t.Fatal(res)
	}
}
