package handlers_test

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"expense-reconciler-go/internal/infrastructure/http/handlers"
)

func TestInboundHandler_DisabledAndAuth(t *testing.T) {
	hDisabled := handlers.InboundHandler{Secret: ""}
	req := httptest.NewRequest(http.MethodPost, "/api/inbound/email", nil)
	rec := httptest.NewRecorder()
	hDisabled.ReceiveEmail(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("esperaba 404 cuando está apagado, got %d", rec.Code)
	}

	h := handlers.InboundHandler{Secret: "mi-secreto-largo"}
	reqBad := httptest.NewRequest(http.MethodPost, "/api/inbound/email", nil)
	reqBad.Header.Set("X-Inbound-Secret", "incorrecto")
	recBad := httptest.NewRecorder()
	h.ReceiveEmail(recBad, reqBad)
	if recBad.Code != http.StatusUnauthorized {
		t.Fatalf("esperaba 401 con secreto inválido, got %d", recBad.Code)
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("tenant_id", "")
	_ = mw.Close()
	reqMissing := httptest.NewRequest(http.MethodPost, "/api/inbound/email", &buf)
	reqMissing.Header.Set("X-Inbound-Secret", "mi-secreto-largo")
	reqMissing.Header.Set("Content-Type", mw.FormDataContentType())
	recMissing := httptest.NewRecorder()
	h.ReceiveEmail(recMissing, reqMissing)
	if recMissing.Code != http.StatusUnprocessableEntity {
		t.Fatalf("esperaba 422 sin tenant_id/batch_id, got %d", recMissing.Code)
	}
}
