package handlers

import (
	"context"
	"net/http"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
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

// ParsePageForTest expone parsePage para pruebas externas.
func ParsePageForTest(w http.ResponseWriter, r *http.Request, sorts map[string]string, defSort, defDir string) (shared.PageRequest, bool, bool) {
	return parsePage(w, r, sorts, defSort, defDir)
}
