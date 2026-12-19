package handlers

import (
	"context"

	rec "expense-reconciler-go/internal/domain/reconciliation"
)

// EnrichDocuments expone enrichDocuments para las pruebas externas
// (test/internal/infrastructure/http/handlers); no es API de producción.
func EnrichDocuments(ctx context.Context, repo rec.Repository, tenantID string, docs []rec.Document) []rec.Document {
	return enrichDocuments(ctx, repo, tenantID, docs)
}

// DocumentsSummary expone documentsSummary para las pruebas externas
// (test/internal/infrastructure/http/handlers); no es API de producción.
func DocumentsSummary(docs []rec.Document) map[string]any {
	return documentsSummary(docs)
}
