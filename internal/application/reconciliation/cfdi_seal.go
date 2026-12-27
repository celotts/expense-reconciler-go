package reconciliation

import (
	"bytes"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
	"time"

	rec "expense-reconciler-go/internal/domain/reconciliation"
)

// Verificación criptográfica REAL del sello del emisor de un CFDI 4.0:
// se reconstruye la cadena original según el orden de campos del Anexo
// 20 (XSLT oficial de cadena original), se lee el certificado X.509 que
// trae el propio XML (Certificado), se comprueba que su número de serie
// sea el NoCertificado declarado, que estuviera vigente en la Fecha del
// comprobante y que la firma RSA-SHA256 (Sello) valide sobre la cadena.
//
// Límites honestos (no se inventa lo que no se puede probar aquí):
//   - El SelloSAT del timbre NO se verifica: exige el certificado del
//     SAT/PAC (NoCertificadoSAT), que no viene en el XML y no se descarga
//     de ninguna URL inventada. Solo se exige que SelloCFD coincida con
//     el Sello del comprobante (el PAC timbró ese mismo sello).
//   - La cadena de confianza del certificado (que lo emitió el SAT) no
//     se valida contra una raíz: eso exige el certificado raíz oficial
//     configurado por el operador. La vigencia ante el SAT sigue siendo
//     la consulta SAT (CFDIStatus=vigente); sello verificado no basta
//     para deducir.
//   - Complementos (Pagos, Nómina, CartaPorte, etc.) no forman parte de
//     la cadena original del Comprobante según el XSLT; quedan fuera,
//     igual que Complemento y Addenda.

type sealResult struct {
	Status  string // rec.SealVerificado | rec.SealInvalido | rec.SealSinVerificar
	Message string
}

type xmlNode struct {
	name     string
	attrs    map[string]string
	children []*xmlNode
}

func (n *xmlNode) attr(name string) string {
	if n == nil {
		return ""
	}
	return n.attrs[name]
}

func (n *xmlNode) child(name string) *xmlNode {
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

func (n *xmlNode) childrenNamed(name string) []*xmlNode {
	var out []*xmlNode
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

func parseXMLTree(data []byte) (*xmlNode, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
	var root *xmlNode
	var stack []*xmlNode
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			node := &xmlNode{name: t.Name.Local, attrs: map[string]string{}}
			for _, a := range t.Attr {
				node.attrs[a.Name.Local] = a.Value
			}
			if len(stack) == 0 {
				if root != nil {
					return nil, fmt.Errorf("más de un nodo raíz")
				}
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
	if root == nil {
		return nil, fmt.Errorf("XML vacío")
	}
	return root, nil
}

// normalizeSpace equivale al normalize-space() del XSLT: colapsa
// espacios/saltos y recorta extremos. Un atributo vacío se omite de la
// cadena (el XSLT solo emite campos presentes y no vacíos).
func normalizeSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

type cadenaBuilder struct{ parts []string }

func (b *cadenaBuilder) add(node *xmlNode, attrs ...string) {
	for _, a := range attrs {
		if v := normalizeSpace(node.attr(a)); v != "" {
			b.parts = append(b.parts, v)
		}
	}
}

func (b *cadenaBuilder) String() string {
	return "||" + strings.Join(b.parts, "|") + "||"
}

// cadenaOriginalCFDI40 reconstruye la cadena original en el orden del
// XSLT oficial (cadenaoriginal_4_0): Comprobante, CfdiRelacionados,
// Emisor, Receptor, Conceptos (con sus impuestos/partes), Impuestos.
// Sello, Certificado, Complemento y Addenda quedan fuera.
func cadenaOriginalCFDI40(root *xmlNode) string {
	b := &cadenaBuilder{}
	b.add(root, "Version", "Serie", "Folio", "Fecha", "FormaPago",
		"NoCertificado", "CondicionesDePago", "SubTotal", "Descuento",
		"Moneda", "TipoCambio", "Total", "TipoDeComprobante",
		"Exportacion", "MetodoPago", "LugarExpedicion", "Confirmacion")
	for _, rel := range root.childrenNamed("CfdiRelacionados") {
		b.add(rel, "TipoRelacion")
		for _, r := range rel.childrenNamed("CfdiRelacionado") {
			b.add(r, "UUID")
		}
	}
	if emisor := root.child("Emisor"); emisor != nil {
		b.add(emisor, "Rfc", "Nombre", "RegimenFiscal", "FacAtrAdquirente")
	}
	if receptor := root.child("Receptor"); receptor != nil {
		b.add(receptor, "Rfc", "Nombre", "DomicilioFiscalReceptor",
			"ResidenciaFiscal", "NumRegIdTrib", "RegimenFiscalReceptor", "UsoCFDI")
	}
	if conceptos := root.child("Conceptos"); conceptos != nil {
		for _, c := range conceptos.childrenNamed("Concepto") {
			b.add(c, "ClaveProdServ", "NoIdentificacion", "Cantidad",
				"ClaveUnidad", "Unidad", "Descripcion", "ValorUnitario",
				"Importe", "Descuento", "ObjetoImp")
			if imp := c.child("Impuestos"); imp != nil {
				if tras := imp.child("Traslados"); tras != nil {
					for _, t := range tras.childrenNamed("Traslado") {
						b.add(t, "Base", "Impuesto", "TipoFactor", "TasaOCuota", "Importe")
					}
				}
				if rets := imp.child("Retenciones"); rets != nil {
					for _, r := range rets.childrenNamed("Retencion") {
						b.add(r, "Base", "Impuesto", "TipoFactor", "TasaOCuota", "Importe")
					}
				}
			}
			for _, aduana := range c.childrenNamed("InformacionAduanera") {
				b.add(aduana, "NumeroPedimento")
			}
			if predial := c.child("CuentaPredial"); predial != nil {
				b.add(predial, "Numero")
			}
			for _, parte := range c.childrenNamed("Parte") {
				b.add(parte, "ClaveProdServ", "NoIdentificacion", "Cantidad",
					"Unidad", "Descripcion", "ValorUnitario", "Importe")
				for _, aduana := range parte.childrenNamed("InformacionAduanera") {
					b.add(aduana, "NumeroPedimento")
				}
			}
		}
	}
	if imp := root.child("Impuestos"); imp != nil {
		b.add(imp, "TotalImpuestosRetenidos")
		if rets := imp.child("Retenciones"); rets != nil {
			for _, r := range rets.childrenNamed("Retencion") {
				b.add(r, "Impuesto", "Importe")
			}
		}
		b.add(imp, "TotalImpuestosTrasladados")
		if tras := imp.child("Traslados"); tras != nil {
			for _, t := range tras.childrenNamed("Traslado") {
				b.add(t, "Base", "Impuesto", "TipoFactor", "TasaOCuota", "Importe")
			}
		}
	}
	return b.String()
}

// verifyCFDSeal verifica el sello del emisor. Nunca devuelve "verificado"
// si falta algo: sin certificado/sello legibles queda sin_verificar y la
// estructura ya marca el problema; con datos presentes pero firma que no
// valida, certificado vencido en la fecha o serie distinta, es inválido.
func verifyCFDSeal(data []byte) sealResult {
	root, err := parseXMLTree(data)
	if err != nil || root.name != "Comprobante" {
		return sealResult{rec.SealSinVerificar, "No se pudo reconstruir la cadena original del XML para verificar el sello."}
	}
	sello := strings.TrimSpace(root.attr("Sello"))
	certificado := strings.TrimSpace(root.attr("Certificado"))
	noCertificado := strings.TrimSpace(root.attr("NoCertificado"))
	if sello == "" || certificado == "" || noCertificado == "" {
		return sealResult{rec.SealSinVerificar, "El XML no trae Sello/Certificado/NoCertificado completos; el sello no se pudo verificar."}
	}
	// SelloCFD del timbre debe ser el mismo sello del comprobante.
	if comp := root.child("Complemento"); comp != nil {
		if timbre := comp.child("TimbreFiscalDigital"); timbre != nil {
			if selloCFD := strings.TrimSpace(timbre.attr("SelloCFD")); selloCFD != "" && selloCFD != sello {
				return sealResult{rec.SealInvalido, "El SelloCFD del timbre no coincide con el Sello del comprobante: el XML fue alterado o no corresponde a su timbre."}
			}
		}
	}
	certDER, err := base64.StdEncoding.DecodeString(certificado)
	if err != nil {
		return sealResult{rec.SealInvalido, "El Certificado del CFDI no es base64 válido; no se puede confiar en el sello."}
	}
	cert, err := x509.ParseCertificate(certDER)
	if err != nil {
		return sealResult{rec.SealInvalido, "El Certificado del CFDI no es un certificado X.509 legible; no se puede confiar en el sello."}
	}
	// En los CSD del SAT el número de serie del certificado son los 20
	// dígitos ASCII del NoCertificado.
	serial := string(cert.SerialNumber.Bytes())
	if serial != noCertificado {
		// Algunos certificados traen la serie como entero: comparar en
		// decimal como respaldo, sin aceptar otra serie distinta.
		if cert.SerialNumber.String() != noCertificado {
			return sealResult{rec.SealInvalido, "El NoCertificado del CFDI no coincide con el número de serie del certificado incluido en el XML."}
		}
	}
	if fecha, ferr := time.Parse("2006-01-02T15:04:05", strings.TrimSpace(root.attr("Fecha"))); ferr == nil {
		if fecha.Before(cert.NotBefore) || fecha.After(cert.NotAfter) {
			return sealResult{rec.SealInvalido, "El certificado del emisor no estaba vigente en la Fecha del CFDI (vigencia del certificado: " +
				cert.NotBefore.Format("2006-01-02") + " a " + cert.NotAfter.Format("2006-01-02") + ")."}
		}
	}
	pub, ok := cert.PublicKey.(*rsa.PublicKey)
	if !ok {
		return sealResult{rec.SealInvalido, "El certificado del CFDI no trae llave pública RSA; el sello CFDI debe ser RSA-SHA256."}
	}
	sig, err := base64.StdEncoding.DecodeString(sello)
	if err != nil {
		return sealResult{rec.SealInvalido, "El Sello del CFDI no es base64 válido."}
	}
	cadena := cadenaOriginalCFDI40(root)
	digest := sha256.Sum256([]byte(cadena))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig); err != nil {
		return sealResult{rec.SealInvalido, "El sello del CFDI no verifica contra su cadena original y certificado: el XML pudo alterarse después de firmarse. Pide al proveedor que lo reexpida."}
	}
	return sealResult{rec.SealVerificado, "Sello del emisor verificado: la firma RSA-SHA256 valida sobre la cadena original con el certificado incluido (serie " + noCertificado + "). El SelloSAT del timbre y la vigencia ante el SAT se verifican aparte."}
}
