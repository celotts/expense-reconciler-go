package ai

import (
	"context"
	"strings"

	"expense-reconciler-go/internal/application/ports"
)

// MockExtractor is deterministic and honest: for images/PDFs it invents
// nothing and marks the document as pending manual capture.
type MockExtractor struct{}

func (MockExtractor) Extract(_ context.Context, fileName, mime string, _ []byte) (*ports.Extracted, error) {
	kind := "ticket"
	if strings.Contains(mime, "pdf") || strings.HasSuffix(strings.ToLower(fileName), ".pdf") {
		kind = "factura"
	}
	return &ports.Extracted{
		Kind: kind, Currency: "MXN", Pending: true, Provenance: "sin_lectura_automatica",
		Reason: "No se pudo leer automáticamente; captura los datos del comprobante para validarlo.",
	}, nil
}
