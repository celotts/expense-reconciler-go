package sat

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"expense-reconciler-go/internal/infrastructure/outbound"
)

// Estados persistibles de CFDIStatus. "sin_verificar" y "no_encontrado"
// son resultados reales de la consulta (o de no poder consultarla) y
// deben guardarse tal cual: nunca se convierten en "vigente" ni en
// "desconocido" para que el comprobante parezca deducible.
const (
	StatusVigente      = "vigente"
	StatusCancelado    = "cancelado"
	StatusNoEncontrado = "no_encontrado"
	StatusSinVerificar = "sin_verificar"
)

var (
	uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	rfcRe  = regexp.MustCompile(`^[A-ZÑ&]{3,4}[0-9]{6}[A-Z0-9]{3}$`)
)

type Client struct {
	URL  string
	HTTP *http.Client
}
type Result struct {
	Status  string
	Message string
}

func sinVerificar(msg string) Result { return Result{Status: StatusSinVerificar, Message: msg} }

func (c Client) Verify(ctx context.Context, uuid, issuerRFC, receiverRFC string, totalCents int64) (Result, error) {
	// Nada del documento entra crudo al SOAP: formato estricto o no se consulta.
	uuid = strings.ToUpper(strings.TrimSpace(uuid))
	issuerRFC = strings.ToUpper(strings.TrimSpace(issuerRFC))
	receiverRFC = strings.ToUpper(strings.TrimSpace(receiverRFC))
	if !uuidRe.MatchString(uuid) || !rfcRe.MatchString(issuerRFC) || !rfcRe.MatchString(receiverRFC) || totalCents < 0 {
		return sinVerificar("El CFDI no trae UUID/RFC/total con formato válido para consultar al SAT; queda sin verificar y no deducible."), nil
	}
	total := fmt.Sprintf("%d.%02d", totalCents/100, totalCents%100)
	expr := fmt.Sprintf("?re=%s&rr=%s&tt=%s&id=%s", issuerRFC, receiverRFC, total, uuid)
	body := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?><soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/" xmlns:tem="http://tempuri.org/"><soapenv:Body><tem:Consulta><tem:expresionImpresa><![CDATA[%s]]></tem:expresionImpresa></tem:Consulta></soapenv:Body></soapenv:Envelope>`, expr)
	endpoint := c.URL
	if endpoint == "" {
		endpoint = "https://consultaqr.facturaelectronica.sat.gob.mx/ConsultaCFDIService.svc"
	}
	// https público sin usuario/fragmento; http solo loopback de prueba.
	// Una IP privada/metadata literal o un hostname que resuelva a ella
	// (rebinding) no se consulta: la respuesta decide deducibilidad.
	u, err := outbound.ValidatePublicURL(endpoint, true)
	if err != nil {
		return sinVerificar("La dirección del servicio SAT no es segura (debe ser https público); queda sin verificar."), nil
	}
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, strings.NewReader(body))
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Content-Type", "text/xml; charset=utf-8")
	req.Header.Set("SOAPAction", "http://tempuri.org/IConsultaCFDIService/Consulta")
	hc := c.HTTP
	if hc == nil {
		if u.Scheme == "https" {
			// Marcado fijado a IP pública: un hostname SAT que resuelva a
			// LAN/metadata (rebinding) se bloquea al conectar.
			hc = outbound.PublicHTTPClient(10 * time.Second)
		} else {
			hc = &http.Client{Timeout: 10 * time.Second}
		}
	}
	// Sin redirecciones que bajen de https ni a otro host: la respuesta
	// decide deducibilidad, no se acepta de un destino distinto.
	clone := *hc
	prevRedirect := clone.CheckRedirect
	clone.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		// Mismo host exacto (con puerto) y mismo esquema que el endpoint
		// consultado: ni otro dominio/puerto ni bajar de https a http,
		// aunque el destino también sea https o localhost.
		if len(via) >= 3 || !strings.EqualFold(r.URL.Host, u.Host) || r.URL.Scheme != u.Scheme || r.URL.User != nil {
			return fmt.Errorf("redirección SAT no permitida")
		}
		if prevRedirect != nil {
			return prevRedirect(r, via)
		}
		return nil
	}
	resp, err := clone.Do(req)
	if err != nil {
		return sinVerificar("El SAT no respondió; queda sin verificar y no deducible hasta confirmarlo."), nil
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != http.StatusOK {
		return sinVerificar(fmt.Sprintf("El SAT respondió con error (HTTP %d); queda sin verificar y no deducible hasta confirmarlo.", resp.StatusCode)), nil
	}
	estado, codigo, ok := parseConsulta(data)
	if !ok {
		return sinVerificar("Respuesta SAT no concluyente; queda sin verificar y no deducible hasta confirmarlo."), nil
	}
	switch {
	case strings.EqualFold(estado, "Vigente"):
		return Result{Status: StatusVigente, Message: "CFDI vigente según consulta pública SAT."}, nil
	case strings.EqualFold(estado, "Cancelado"):
		return Result{Status: StatusCancelado, Message: "CFDI cancelado según consulta pública SAT: no comprueba el gasto ni es deducible."}, nil
	case strings.Contains(codigo, "N - 602") || strings.EqualFold(estado, "No encontrado"):
		return Result{Status: StatusNoEncontrado, Message: "El SAT no encontró el CFDI con esos datos: no es deducible; pide el XML correcto o refacturación."}, nil
	default:
		return sinVerificar("Respuesta SAT no concluyente; queda sin verificar y no deducible hasta confirmarlo."), nil
	}
}

// parseConsulta lee Estado/CodigoEstatus como XML (no por subcadena: un
// texto que mencione "vigente" en otro nodo no debe validar nada). Si
// Estado o CodigoEstatus aparecen más de una vez se rechaza la respuesta
// entera: el último valor no debe tapar al primero (p. ej. un segundo
// <Estado>Vigente</Estado> tras un Cancelado), ni siquiera si repiten el
// mismo texto o el primero viene vacío.
func parseConsulta(data []byte) (estado, codigo string, ok bool) {
	if bytes.Contains(bytes.ToUpper(data), []byte("<!DOCTYPE")) {
		return "", "", false
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	seen := map[string]bool{}
	var cur string
	depth, curDepth := 0, -1
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", "", false
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if t.Name.Local == "Estado" || t.Name.Local == "CodigoEstatus" {
				if seen[t.Name.Local] {
					return "", "", false
				}
				seen[t.Name.Local] = true
				cur, curDepth = t.Name.Local, depth
			}
		case xml.CharData:
			if cur == "" || depth != curDepth {
				continue
			}
			// El texto puede llegar en varios tokens (entidades/CDATA):
			// se acumula, no se sobrescribe.
			if cur == "Estado" {
				estado += string(t)
			} else {
				codigo += string(t)
			}
		case xml.EndElement:
			if cur != "" && depth == curDepth && t.Name.Local == cur {
				cur, curDepth = "", -1
			}
			depth--
		}
	}
	estado, codigo = strings.TrimSpace(estado), strings.TrimSpace(codigo)
	return estado, codigo, estado != "" || codigo != ""
}
