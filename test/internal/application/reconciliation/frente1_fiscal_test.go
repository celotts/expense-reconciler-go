package reconciliation_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"

	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
)

// CFDI firmado de verdad en la prueba: certificado X.509 con serie ASCII
// de 20 dígitos y firma RSA-SHA256 sobre la cadena original CFDI 4.0.
func signedCFDI(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	noCert := "00001000000500000001"
	tmpl := &x509.Certificate{
		SerialNumber: new(big.Int).SetBytes([]byte(noCert)),
		Subject:      pkix.Name{CommonName: "Proveedor Prueba SA de CV", SerialNumber: "ABC010101AA1"},
		NotBefore:    time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:     time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cadena := "||4.0|A|1|2026-01-15T10:30:00|03|" + noCert +
		"|1000.00|MXN|1160.00|I|01|PUE|76000" +
		"|ABC010101AA1|Proveedor Prueba SA de CV|601" +
		"|XAXX010101000|Empresa Prueba SA de CV|76000|601|G03" +
		"|80101500|1|E48|Servicio de prueba|1000.00|1000.00|02" +
		"|1000.00|002|Tasa|0.160000|160.00" +
		"|160.00|1000.00|002|Tasa|0.160000|160.00||"
	digest := sha256.Sum256([]byte(cadena))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	sello := base64.StdEncoding.EncodeToString(sig)
	certificado := base64.StdEncoding.EncodeToString(der)
	selloSAT := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("sello-sat-de-prueba-", 8)))
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<cfdi:Comprobante xmlns:cfdi="http://www.sat.gob.mx/cfd/4" Version="4.0" Serie="A" Folio="1" Fecha="2026-01-15T10:30:00" FormaPago="03" NoCertificado="%s" SubTotal="1000.00" Moneda="MXN" Total="1160.00" TipoDeComprobante="I" Exportacion="01" MetodoPago="PUE" LugarExpedicion="76000" Sello="%s" Certificado="%s">
<cfdi:Emisor Rfc="ABC010101AA1" Nombre="Proveedor Prueba SA de CV" RegimenFiscal="601"/>
<cfdi:Receptor Rfc="XAXX010101000" Nombre="Empresa Prueba SA de CV" DomicilioFiscalReceptor="76000" RegimenFiscalReceptor="601" UsoCFDI="G03"/>
<cfdi:Conceptos><cfdi:Concepto ClaveProdServ="80101500" Cantidad="1" ClaveUnidad="E48" Descripcion="Servicio de prueba" ValorUnitario="1000.00" Importe="1000.00" ObjetoImp="02">
<cfdi:Impuestos><cfdi:Traslados><cfdi:Traslado Base="1000.00" Impuesto="002" TipoFactor="Tasa" TasaOCuota="0.160000" Importe="160.00"/></cfdi:Traslados></cfdi:Impuestos>
</cfdi:Concepto></cfdi:Conceptos>
<cfdi:Impuestos TotalImpuestosTrasladados="160.00"><cfdi:Traslados><cfdi:Traslado Base="1000.00" Impuesto="002" TipoFactor="Tasa" TasaOCuota="0.160000" Importe="160.00"/></cfdi:Traslados></cfdi:Impuestos>
<cfdi:Complemento><tfd:TimbreFiscalDigital xmlns:tfd="http://www.sat.gob.mx/TimbreFiscalDigital" Version="1.1" UUID="12345678-1234-1234-1234-1234567890AB" FechaTimbrado="2026-01-15T10:31:00" RfcProvCertif="AAA010101AAA" SelloCFD="%s" NoCertificadoSAT="00001000000500000002" SelloSAT="%s"/></cfdi:Complemento>
</cfdi:Comprobante>`, noCert, sello, certificado, sello, selloSAT)
}

func TestSelloCFDVerificadoYAlteradoInvalido(t *testing.T) {
	xml := signedCFDI(t)
	e, err := appreconciliation.ParseCFDI([]byte(xml))
	if err != nil {
		t.Fatal(err)
	}
	if e.SealStatus != rec.SealVerificado {
		t.Fatalf("sello firmado debe verificar: %s %s issues=%v", e.SealStatus, e.SealMessage, e.StructureIssues)
	}
	if e.Pending {
		t.Fatalf("CFDI firmado y cuadrado no debe quedar pendiente: %s", e.Reason)
	}
	// Alterar el total después de firmar rompe la cadena original.
	alterado := strings.Replace(xml, `Total="1160.00"`, `Total="1161.00"`, 1)
	e2, err := appreconciliation.ParseCFDI([]byte(alterado))
	if err != nil {
		t.Fatal(err)
	}
	if e2.SealStatus != rec.SealInvalido || !e2.Pending {
		t.Fatalf("XML alterado debe ser sello inválido y pendiente: %+v", e2)
	}
	// SelloCFD distinto al Sello también invalida.
	otro := strings.Replace(xml, `SelloCFD="`, `SelloCFD="AAAA`, 1)
	e3, err := appreconciliation.ParseCFDI([]byte(otro))
	if err != nil {
		t.Fatal(err)
	}
	if e3.SealStatus != rec.SealInvalido {
		t.Fatalf("SelloCFD distinto debe invalidar: %+v", e3)
	}
}

func TestCatalogoCSVValidaYRechazaTodoONada(t *testing.T) {
	items, errs := appreconciliation.ParseCatalogCSV("cuenta_contable",
		[]byte("codigo,nombre\n601-01,Servicios\n602-01,Papelería\n"))
	if len(errs) != 0 || len(items) != 2 {
		t.Fatalf("CSV válido: items=%v errs=%v", items, errs)
	}
	if _, errs := appreconciliation.ParseCatalogCSV("cuenta_contable",
		[]byte("codigo,nombre\n601-01,Servicios\n601-01,Repetida\n")); len(errs) == 0 {
		t.Fatal("código repetido debe rechazar el archivo")
	}
	prov, errs := appreconciliation.ParseCatalogCSV("proveedor",
		[]byte("rfc,nombre\nABC010101AA1,Proveedor SA\n"))
	if len(errs) != 0 || len(prov) != 1 || prov[0].Code != "ABC010101AA1" {
		t.Fatalf("proveedor por RFC: %v %v", prov, errs)
	}
	if _, errs := appreconciliation.ParseCatalogCSV("proveedor",
		[]byte("rfc,nombre\nNO-ES-RFC,Proveedor SA\n")); len(errs) == 0 {
		t.Fatal("RFC inválido debe rechazar")
	}
	if _, errs := appreconciliation.ParseCatalogCSV("categoria",
		[]byte("otra,cosa\nx,y\n")); len(errs) == 0 {
		t.Fatal("encabezado sin codigo/nombre debe rechazar")
	}
}

func TestEFOSCSVYFailClosedSinLista(t *testing.T) {
	entries, errs := appreconciliation.ParseEFOSCSV([]byte(
		"RFC,Nombre,Situación\nABC010101AA1,Proveedor,Definitivo\nXYZ010101AA1,Otro,Presunto\n"))
	if len(errs) != 0 || entries["ABC010101AA1"] != "definitivo" || entries["XYZ010101AA1"] != "presunto" {
		t.Fatalf("lista 69-B: %v %v", entries, errs)
	}
	if _, errs := appreconciliation.ParseEFOSCSV([]byte("foo,bar\n1,2\n")); len(errs) == 0 {
		t.Fatal("sin columnas RFC/Situación debe rechazar, no inventar formato")
	}
	if _, errs := appreconciliation.ParseEFOSCSV([]byte("RFC,Situación\n")); len(errs) == 0 {
		t.Fatal("lista vacía debe rechazar y conservar la anterior")
	}
	// Sin repo/lista: nunca limpio.
	svc := appreconciliation.CatalogService{}
	status, _ := svc.CheckEFOS(context.Background(), "t1", "ABC010101AA1")
	if status != rec.EFOSSinVerificar {
		t.Fatalf("sin lista debe ser sin_verificar, no %s", status)
	}
}

type frente1AllocRepo struct {
	*fakeMatchRepo
	allocations map[string]int64
}

func (f *frente1AllocRepo) CreateMatchesAllocated(_ context.Context, _, _, txnID string, docIDs []string, kind string, _ map[string]int, _ map[string]string, allocations map[string]int64) ([]rec.Match, error) {
	f.allocations = allocations
	out := []rec.Match{}
	for _, id := range docIDs {
		out = append(out, rec.Match{DocumentID: id, BankTransactionID: txnID, Kind: kind,
			AllocatedCents: allocations[id], DocumentTotalCents: f.docs[id].TotalCents})
	}
	return out, nil
}

func TestAsignacionParcialManualYTope(t *testing.T) {
	repo, svc := matchFixture()
	allocRepo := &frente1AllocRepo{fakeMatchRepo: repo}
	svc.Repo = allocRepo
	actor := appreconciliation.Actor{ID: "u1", Name: "Contador", TenantID: "t1", Role: "contador"}
	docID, total, txnID := "d-ok", int64(11600), "t-cargo"
	matches, err := svc.ManualAllocated(context.Background(), actor, []string{docID}, txnID,
		map[string]int64{docID: total / 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 || matches[0].AllocatedCents != total/2 {
		t.Fatalf("asignación parcial: %+v", matches)
	}
	if _, err := svc.ManualAllocated(context.Background(), actor, []string{docID}, txnID,
		map[string]int64{docID: total + 1}); err == nil {
		t.Fatal("asignar más de lo que falta debe rechazarse")
	}
	if _, err := svc.ManualAllocated(context.Background(), actor, []string{docID}, txnID,
		map[string]int64{"otro": 100}); err == nil {
		t.Fatal("asignación para comprobante no elegido debe rechazarse")
	}
}

func TestFiscalBlockSelloYEFOS(t *testing.T) {
	d := rec.Document{CFDISealStatus: rec.SealInvalido}
	if d.FiscalBlockReason() == "" {
		t.Fatal("sello inválido debe bloquear")
	}
	d = rec.Document{EFOSStatus: rec.EFOSDefinitivo}
	if d.FiscalBlockReason() == "" {
		t.Fatal("EFOS definitivo debe bloquear")
	}
	d = rec.Document{CFDISealStatus: rec.SealVerificado, EFOSStatus: rec.EFOSNoListado}
	if d.FiscalBlockReason() != "" {
		t.Fatal("verificado y no listado no bloquea")
	}
	// IVA no acredita con sello inválido aunque sea deducible/vigente.
	iva := int64(16000)
	ded := true
	doc := rec.Document{Kind: "cfdi", UUID: "12345678-1234-1234-1234-1234567890AB",
		CFDIStatus: "vigente", CFDIType: "I", IVACents: iva, TaxCents: iva,
		Deductible: &ded, CFDISealStatus: rec.SealInvalido}
	doc.ApplyServerTaxRules()
	if doc.CreditableIVACents != 0 || doc.NonCreditableIVACents != iva {
		t.Fatalf("sello inválido no acredita IVA: %+v", doc)
	}
}
