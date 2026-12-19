package ai

import "expense-reconciler-go/internal/application/ports"

// ParseInvoiceText expone parseInvoiceText para las pruebas externas
// (test/internal/infrastructure/ai); no es API de producción.
func ParseInvoiceText(text string) (*ports.Extracted, bool) {
	return parseInvoiceText(text)
}
