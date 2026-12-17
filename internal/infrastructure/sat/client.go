package sat

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

type Client struct {
	URL  string
	HTTP *http.Client
}
type Result struct {
	Status  string
	Message string
}

func (c Client) Verify(ctx context.Context, uuid, issuerRFC, receiverRFC string, totalCents int64) (Result, error) {
	total := fmt.Sprintf("%d.%02d", totalCents/100, totalCents%100)
	expr := fmt.Sprintf("?re=%s&rr=%s&tt=%s&id=%s", issuerRFC, receiverRFC, total, uuid)
	body := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?><soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/" xmlns:tem="http://tempuri.org/"><soapenv:Body><tem:Consulta><tem:expresionImpresa><![CDATA[%s]]></tem:expresionImpresa></tem:Consulta></soapenv:Body></soapenv:Envelope>`, expr)
	url := c.URL
	if url == "" {
		url = "https://consultaqr.facturaelectronica.sat.gob.mx/ConsultaCFDIService.svc"
	}
	req, err := http.NewRequestWithContext(ctx, "POST", url, strings.NewReader(body))
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Content-Type", "text/xml; charset=utf-8")
	req.Header.Set("SOAPAction", "http://tempuri.org/IConsultaCFDIService/Consulta")
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return Result{Status: "sin_verificar", Message: "El SAT no respondió; queda sin verificar."}, nil
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	text := string(data)
	estado := extract(text, "Estado")
	codigo := extract(text, "CodigoEstatus")
	switch {
	case strings.Contains(strings.ToLower(estado), "vigente"):
		return Result{Status: "vigente", Message: "CFDI vigente según consulta pública SAT."}, nil
	case strings.Contains(strings.ToLower(estado), "cancelado"):
		return Result{Status: "cancelado", Message: "CFDI cancelado según consulta pública SAT."}, nil
	case strings.Contains(codigo, "N - 602") || strings.Contains(strings.ToLower(text), "no encontrado"):
		return Result{Status: "no_encontrado", Message: "El SAT no encontró el CFDI con esos datos."}, nil
	default:
		return Result{Status: "sin_verificar", Message: "Respuesta SAT no concluyente; queda sin verificar."}, nil
	}
}
func extract(s, tag string) string {
	re := regexp.MustCompile(`(?s)<[^>]*` + tag + `[^>]*>([^<]*)</`)
	m := re.FindStringSubmatch(s)
	if len(m) > 1 {
		return strings.TrimSpace(m[1])
	}
	return ""
}
