package reconciliation

import (
	"context"

	rec "expense-reconciler-go/internal/domain/reconciliation"
)

// Este archivo expone, solo como envolturas delgadas, tres símbolos
// internos que las pruebas externas (test/internal/application/
// reconciliation, paquete reconciliation_test) necesitan ejercitar
// directamente. No contiene lógica nueva: cada envoltura delega en la
// implementación interna existente, sin cambiar su comportamiento.
// No usar estas envolturas desde código de producción; para eso están
// las rutas públicas de cada servicio (Upload, ApproveDocument,
// ParseBankPDF, etc.).

// Finalize delega en finalize: detección de duplicado por contenido y
// compuerta aritmética/de hallazgos sobre el comprobante.
func (s IngestionService) Finalize(ctx context.Context, d *rec.Document, pending bool, pendingReason string) error {
	return s.finalize(ctx, d, pending, pendingReason)
}

// ParseBankPDFText delega en parseBankPDFText: reconoce renglones de
// estados de cuenta mexicanos ya convertidos a texto.
func ParseBankPDFText(text string) ([]rec.BankTransaction, []string, error) {
	return parseBankPDFText(text)
}

// MagicMatches delega en magicMatches: verifica la firma real del
// archivo contra su extensión.
func MagicMatches(ext string, data []byte) bool {
	return magicMatches(ext, data)
}
