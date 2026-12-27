package reconciliation_test

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/xml"
	"io"
	"math/big"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
)

// sampleCFDI es un CFDI 4.0 estructuralmente completo (tipo I, timbre,
// desglose IVA) firmado DE VERDAD en la prueba: certificado X.509 con
// serie ASCII igual al NoCertificado y firma RSA-SHA256 sobre la cadena
// original (ver mustSignedSampleCFDI). Sin sello válido debe quedar en
// revisión; las variantes que cambian campos de la cadena (fecha,
// traslados) se vuelven a firmar con resignCFDI, igual que haría el
// emisor, para no debilitar la verificación de producción.
const sampleCFDIUnsigned = `<?xml version="1.0" encoding="UTF-8"?>
<cfdi:Comprobante xmlns:cfdi="http://www.sat.gob.mx/cfd/4" xmlns:tfd="http://www.sat.gob.mx/TimbreFiscalDigital" Version="4.0" Serie="A" Folio="123" Fecha="2026-01-15T10:30:00" Sello="__SELLO__" NoCertificado="00001000000500000001" Certificado="__CERTIFICADO__" SubTotal="1000.00" Descuento="0.00" Moneda="MXN" Total="1160.00" TipoDeComprobante="I" FormaPago="03" MetodoPago="PUE" LugarExpedicion="76000">
<cfdi:Emisor Rfc="ABC010101AA1" Nombre="Proveedor Demo SA de CV" RegimenFiscal="601"/>
<cfdi:Receptor Rfc="DEM010101AAA" Nombre="Empresa Demo" DomicilioFiscalReceptor="76000" RegimenFiscalReceptor="601" UsoCFDI="G03"/>
<cfdi:Conceptos><cfdi:Concepto ClaveProdServ="80101500" Cantidad="1" ClaveUnidad="E48" Descripcion="Servicio de consultoría" ValorUnitario="1000.00" Importe="1000.00"/></cfdi:Conceptos>
<cfdi:Impuestos TotalImpuestosTrasladados="160.00"><cfdi:Traslados><cfdi:Traslado Base="1000.00" Impuesto="002" TipoFactor="Tasa" TasaOCuota="0.160000" Importe="160.00"/></cfdi:Traslados></cfdi:Impuestos>
<cfdi:Complemento><tfd:TimbreFiscalDigital Version="1.1" UUID="12345678-1234-1234-1234-1234567890AB" FechaTimbrado="2026-01-15T10:31:00" RfcProvCertif="SAT970701NN3" SelloCFD="__SELLO__" NoCertificadoSAT="00001000000500000002" SelloSAT="AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"/></cfdi:Complemento>
</cfdi:Comprobante>`

var (
	sampleCFDIKey     *rsa.PrivateKey
	sampleCFDICertDER []byte
	sampleCFDIOnce    sync.Once
	sampleCFDI        = mustSignedSampleCFDI()
)

// ensureSampleCFDIKey genera una sola vez la llave y el certificado de
// PRUEBA del emisor demo: serie ASCII de 20 dígitos igual al
// NoCertificado del XML y vigencia que cubre las fechas del fixture.
// No es un CSD real ni del SAT; solo prueba la verificación criptográfica.
func ensureSampleCFDIKey() {
	sampleCFDIOnce.Do(func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		tmpl := &x509.Certificate{
			SerialNumber: new(big.Int).SetBytes([]byte("00001000000500000001")),
			Subject:      pkix.Name{CommonName: "Proveedor Demo SA de CV", SerialNumber: "ABC010101AA1"},
			NotBefore:    time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
			NotAfter:     time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC),
			KeyUsage:     x509.KeyUsageDigitalSignature,
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			panic(err)
		}
		sampleCFDIKey, sampleCFDICertDER = key, der
	})
}

func signSampleCadena(cadena string) (sello, certificado string) {
	ensureSampleCFDIKey()
	digest := sha256.Sum256([]byte(cadena))
	sig, err := rsa.SignPKCS1v15(rand.Reader, sampleCFDIKey, crypto.SHA256, digest[:])
	if err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(sig), base64.StdEncoding.EncodeToString(sampleCFDICertDER)
}

func mustSignedSampleCFDI() string {
	sello, certificado := signSampleCadena(cadenaOriginalFixture(sampleCFDIUnsigned))
	return strings.NewReplacer("__SELLO__", sello, "__CERTIFICADO__", certificado).Replace(sampleCFDIUnsigned)
}

// resignCFDI vuelve a firmar una variante del fixture (p. ej. otra fecha
// u otro desglose IVA/IEPS) con la misma llave de prueba, como haría el
// emisor al reexpedir. Alterar el XML sin resignCFDI debe invalidar el
// sello en producción.
func resignCFDI(xmlText string) string {
	sello, certificado := signSampleCadena(cadenaOriginalFixture(xmlText))
	xmlText = replaceCFDIAttr(xmlText, "Sello", sello)
	xmlText = replaceCFDIAttr(xmlText, "Certificado", certificado)
	xmlText = replaceCFDIAttr(xmlText, "SelloCFD", sello)
	return xmlText
}

func replaceCFDIAttr(xmlText, attr, value string) string {
	re := regexp.MustCompile(`\b` + attr + `="[^"]*"`)
	return re.ReplaceAllString(xmlText, attr+`="`+value+`"`)
}

// cadenaOriginalFixture reconstruye la cadena original CFDI 4.0 en el
// orden del Anexo 20, de forma independiente a producción, para firmar
// el fixture. Sello, Certificado, Complemento y Addenda quedan fuera.
type cfdiFixtureNode struct {
	name     string
	attrs    map[string]string
	children []*cfdiFixtureNode
}

func (n *cfdiFixtureNode) child(name string) *cfdiFixtureNode {
	if n == nil {
		return nil
	}
	for _, c := range n.children {
		if c.name == name {
			return c
		}
	}
	return nil
}

func (n *cfdiFixtureNode) childrenNamed(name string) []*cfdiFixtureNode {
	var out []*cfdiFixtureNode
	if n == nil {
		return out
	}
	for _, c := range n.children {
		if c.name == name {
			out = append(out, c)
		}
	}
	return out
}

func cadenaOriginalFixture(xmlText string) string {
	dec := xml.NewDecoder(bytes.NewReader([]byte(xmlText)))
	dec.Strict = true
	var root *cfdiFixtureNode
	var stack []*cfdiFixtureNode
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			panic(err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			node := &cfdiFixtureNode{name: t.Name.Local, attrs: map[string]string{}}
			for _, a := range t.Attr {
				node.attrs[a.Name.Local] = a.Value
			}
			if len(stack) == 0 {
				root = node
			} else {
				parent := stack[len(stack)-1]
				parent.children = append(parent.children, node)
			}
			stack = append(stack, node)
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	var parts []string
	add := func(node *cfdiFixtureNode, attrs ...string) {
		if node == nil {
			return
		}
		for _, a := range attrs {
			if v := strings.Join(strings.Fields(node.attrs[a]), " "); v != "" {
				parts = append(parts, v)
			}
		}
	}
	add(root, "Version", "Serie", "Folio", "Fecha", "FormaPago",
		"NoCertificado", "CondicionesDePago", "SubTotal", "Descuento",
		"Moneda", "TipoCambio", "Total", "TipoDeComprobante",
		"Exportacion", "MetodoPago", "LugarExpedicion", "Confirmacion")
	for _, rel := range root.childrenNamed("CfdiRelacionados") {
		add(rel, "TipoRelacion")
		for _, r := range rel.childrenNamed("CfdiRelacionado") {
			add(r, "UUID")
		}
	}
	add(root.child("Emisor"), "Rfc", "Nombre", "RegimenFiscal", "FacAtrAdquirente")
	add(root.child("Receptor"), "Rfc", "Nombre", "DomicilioFiscalReceptor",
		"ResidenciaFiscal", "NumRegIdTrib", "RegimenFiscalReceptor", "UsoCFDI")
	if conceptos := root.child("Conceptos"); conceptos != nil {
		for _, c := range conceptos.childrenNamed("Concepto") {
			add(c, "ClaveProdServ", "NoIdentificacion", "Cantidad",
				"ClaveUnidad", "Unidad", "Descripcion", "ValorUnitario",
				"Importe", "Descuento", "ObjetoImp")
			if imp := c.child("Impuestos"); imp != nil {
				if tras := imp.child("Traslados"); tras != nil {
					for _, t := range tras.childrenNamed("Traslado") {
						add(t, "Base", "Impuesto", "TipoFactor", "TasaOCuota", "Importe")
					}
				}
				if rets := imp.child("Retenciones"); rets != nil {
					for _, r := range rets.childrenNamed("Retencion") {
						add(r, "Base", "Impuesto", "TipoFactor", "TasaOCuota", "Importe")
					}
				}
			}
			for _, aduana := range c.childrenNamed("InformacionAduanera") {
				add(aduana, "NumeroPedimento")
			}
			if predial := c.child("CuentaPredial"); predial != nil {
				add(predial, "Numero")
			}
			for _, parte := range c.childrenNamed("Parte") {
				add(parte, "ClaveProdServ", "NoIdentificacion", "Cantidad",
					"Unidad", "Descripcion", "ValorUnitario", "Importe")
				for _, aduana := range parte.childrenNamed("InformacionAduanera") {
					add(aduana, "NumeroPedimento")
				}
			}
		}
	}
	if imp := root.child("Impuestos"); imp != nil {
		add(imp, "TotalImpuestosRetenidos")
		if rets := imp.child("Retenciones"); rets != nil {
			for _, r := range rets.childrenNamed("Retencion") {
				add(r, "Impuesto", "Importe")
			}
		}
		add(imp, "TotalImpuestosTrasladados")
		if tras := imp.child("Traslados"); tras != nil {
			for _, t := range tras.childrenNamed("Traslado") {
				add(t, "Base", "Impuesto", "TipoFactor", "TasaOCuota", "Importe")
			}
		}
	}
	return "||" + strings.Join(parts, "|") + "||"
}

func TestParseCFDI(t *testing.T) {
	e, err := appreconciliation.ParseCFDI([]byte(sampleCFDI))
	if err != nil {
		t.Fatal(err)
	}
	if e.IssuerRFC != "ABC010101AA1" || e.ReceiverRFC != "DEM010101AAA" || e.TotalCents != 116000 || e.TaxCents != 16000 || e.SubtotalCents != 100000 {
		t.Fatalf("%+v", e)
	}
	if e.UUID == "" || e.IssuedAt != "2026-01-15" || e.Folio != "A123" || !strings.Contains(e.Description, "consultoría") {
		t.Fatalf("%+v", e)
	}
	if _, err := appreconciliation.ParseCFDI([]byte("<xml/>")); err == nil {
		t.Fatal("expected error")
	}
}

func TestParseBankCSV(t *testing.T) {
	csvData := "Fecha,Descripción,Referencia,Cargo,Abono,Saldo\n15/01/2026,PAGO PROVEEDOR,REF1,\"1,160.00\",,\"8,840.00\"\n2026-01-16,DEPOSITO,, ,5000.00,13840.00\nmal,PAGO,,10,,\n"
	txns, errs, err := appreconciliation.ParseBankCSV([]byte(csvData))
	if err != nil {
		t.Fatal(err)
	}
	if len(txns) != 2 || len(errs) != 1 {
		t.Fatalf("txns=%d errs=%v", len(txns), errs)
	}
	if txns[0].AmountCents != -116000 || txns[0].TxnDate != "2026-01-15" || txns[1].AmountCents != 500000 {
		t.Fatalf("%+v", txns)
	}
	// monto firmado + separador ;
	txns2, _, err := appreconciliation.ParseBankCSV([]byte("fecha;concepto;monto\n01/02/2026;CARGO;-250.50\n"))
	if err != nil || len(txns2) != 1 || txns2[0].AmountCents != -25050 {
		t.Fatalf("%+v %v", txns2, err)
	}
}

func TestRenderXLSX(t *testing.T) {
	b, err := appreconciliation.RenderXLSX("conciliacion", [][]string{{"A", "B"}, {"1", "2"}})
	if err != nil || len(b) < 100 || b[0] != 'P' || b[1] != 'K' {
		t.Fatalf("xlsx inválido %v", err)
	}
}

func TestParseCFDIEstricto40(t *testing.T) {
	ieps := strings.Replace(sampleCFDI, `<cfdi:Traslado Base="1000.00" Impuesto="002" TipoFactor="Tasa" TasaOCuota="0.160000" Importe="160.00"/>`,
		`<cfdi:Traslado Base="1000.00" Impuesto="002" TipoFactor="Tasa" TasaOCuota="0.100000" Importe="100.00"/><cfdi:Traslado Base="1000.00" Impuesto="003" TipoFactor="Tasa" TasaOCuota="0.060000" Importe="60.00"/>`, 1)
	// Otro desglose IVA/IEPS = otra cadena original: se vuelve a firmar
	// con la llave de prueba, como reexpediría el emisor.
	e, err := appreconciliation.ParseCFDI([]byte(resignCFDI(ieps)))
	if err != nil {
		t.Fatal(err)
	}
	if e.IVACents != 10000 || e.IEPSCents != 6000 || e.TaxCents != 16000 || e.IssuerRegimen != "601" || e.Pending || !e.SealPresent || e.CFDIType != "I" {
		t.Fatalf("IVA/IEPS/régimen: %+v", e)
	}
	if _, err := appreconciliation.ParseCFDI([]byte(strings.Replace(sampleCFDI, `Version="4.0"`, `Version="3.3"`, 1))); err == nil {
		t.Fatal("3.3 debe rechazarse como en cfdi_parser.py")
	}
	if _, err := appreconciliation.ParseCFDI([]byte(`<!DOCTYPE x [<!ENTITY e "x">]>` + sampleCFDI)); err == nil {
		t.Fatal("XXE debe rechazarse")
	}
}
