package handlers_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	apprec "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	handlers "expense-reconciler-go/internal/infrastructure/http/handlers"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
	"expense-reconciler-go/internal/infrastructure/security"
)

// fakeStatementTxnsRepo: solo lo que toca StatementTransactions; el resto
// de la interfaz queda embebido (nil) y explotaría si alguien lo llama.
type fakeStatementTxnsRepo struct {
	rec.Repository
	stmt *rec.BankStatement
	txns []rec.BankTransaction
}

func (f *fakeStatementTxnsRepo) GetBankStatement(_ context.Context, tenantID, id string) (*rec.BankStatement, error) {
	if f.stmt == nil || f.stmt.TenantID != tenantID || f.stmt.ID != id {
		return nil, shared.ErrNotFound
	}
	cp := *f.stmt
	return &cp, nil
}
func (f *fakeStatementTxnsRepo) ListBankStatements(_ context.Context, _, _ string) ([]rec.BankStatement, error) {
	return []rec.BankStatement{*f.stmt}, nil
}
func (f *fakeStatementTxnsRepo) ListBankStatementTransactions(_ context.Context, tenantID, statementID string) ([]rec.BankTransaction, error) {
	out := []rec.BankTransaction{}
	for _, t := range f.txns {
		if t.TenantID == tenantID && t.StatementID == statementID {
			out = append(out, t)
		}
	}
	return out, nil
}

func statementTxnsRequest(t *testing.T, h handlers.TransactionHandler, tenantID, id string) *httptest.ResponseRecorder {
	return statementTxnsRequestQuery(t, h, tenantID, id, "")
}

func statementTxnsRequestQuery(t *testing.T, h handlers.TransactionHandler, tenantID, id, query string) *httptest.ResponseRecorder {
	t.Helper()
	jwt := security.JWTManager{Secret: []byte("secreto-de-prueba-suficiente"), TTL: time.Hour}
	token, err := jwt.Issue(security.Claims{Subject: "u1", TenantID: tenantID, Role: "admin", Name: "Admin Demo", JTI: "j1"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/bank-statements/"+id+"/transactions?"+query, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.SetPathValue("id", id)
	recorder := httptest.NewRecorder()
	middleware.Authenticator{JWT: jwt}.Handler(http.HandlerFunc(h.StatementTransactions)).ServeHTTP(recorder, req)
	return recorder
}

// La comparación recibe TODOS los movimientos del documento (más que una
// página de 100), en orden del documento, sin paginación ni tope.
func TestStatementTransactionsTodosEnOrdenDelDocumento(t *testing.T) {
	repo := &fakeStatementTxnsRepo{stmt: &rec.BankStatement{ID: "st1", TenantID: "t1", BatchID: "b1", ParsedCount: 250}}
	for i := 1; i <= 250; i++ {
		repo.txns = append(repo.txns, rec.BankTransaction{
			ID: fmt.Sprintf("x%d", i), TenantID: "t1", BatchID: "b1", StatementID: "st1",
			StatementSeq: i, Seq: int64(i), TxnDate: "2026-01-15",
			Description: fmt.Sprintf("MOV %d", i), AmountCents: int64(-i * 100), Status: "sin_conciliar",
		})
	}
	// Ruido que no debe entrar: otro documento y otra empresa.
	repo.txns = append(repo.txns,
		rec.BankTransaction{ID: "otro-doc", TenantID: "t1", StatementID: "st2", StatementSeq: 1},
		rec.BankTransaction{ID: "otra-empresa", TenantID: "t2", StatementID: "st1", StatementSeq: 1},
	)
	h := handlers.TransactionHandler{Service: apprec.IngestionService{Repo: repo}}
	res := statementTxnsRequest(t, h, "t1", "st1")
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	var body struct {
		Total        int                   `json:"total"`
		Transactions []rec.BankTransaction `json:"transactions"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Total != 250 || len(body.Transactions) != 250 {
		t.Fatalf("total=%d len=%d, esperaba 250 sin tope", body.Total, len(body.Transactions))
	}
	for i, txn := range body.Transactions {
		if txn.StatementSeq != i+1 {
			t.Fatalf("orden del documento roto en %d: %+v", i, txn)
		}
	}
}

// Otra empresa no ve el documento ni sus movimientos: 404 genérico.
func TestStatementTransactionsOtraEmpresa404(t *testing.T) {
	repo := &fakeStatementTxnsRepo{stmt: &rec.BankStatement{ID: "st1", TenantID: "t1", BatchID: "b1"}}
	var audits []string
	h := handlers.TransactionHandler{
		Service: apprec.IngestionService{Repo: repo},
		Audit:   func(_ context.Context, _, _, _, action, _ string) { audits = append(audits, action) },
	}
	res := statementTxnsRequest(t, h, "otra-empresa", "st1")
	if res.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	if len(audits) != 1 || audits[0] != "acceso_estado_cuenta_no_encontrado" {
		t.Fatalf("auditoría: %v", audits)
	}
}

func TestStatementTransactionsPaginaEnOrdenDelDocumento(t *testing.T) {
	repo := &fakeStatementTxnsRepo{stmt: &rec.BankStatement{ID: "st1", TenantID: "t1", BatchID: "b1", ParsedCount: 250}}
	for i := 1; i <= 250; i++ {
		repo.txns = append(repo.txns, rec.BankTransaction{
			ID: fmt.Sprintf("x%d", i), TenantID: "t1", BatchID: "b1", StatementID: "st1",
			StatementSeq: i, Seq: int64(i), TxnDate: "2026-01-15",
			Description: fmt.Sprintf("MOV %d", i), AmountCents: int64(-i * 100), Status: "sin_conciliar",
		})
	}
	h := handlers.TransactionHandler{Service: apprec.IngestionService{Repo: repo}}
	res := statementTxnsRequestQuery(t, h, "t1", "st1", "page=2&page_size=100")
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	var body struct {
		Page         int                   `json:"page"`
		PageSize     int                   `json:"page_size"`
		Total        int                   `json:"total"`
		TotalPages   int                   `json:"total_pages"`
		Transactions []rec.BankTransaction `json:"transactions"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Page != 2 || body.PageSize != 100 || body.Total != 250 || body.TotalPages != 3 || len(body.Transactions) != 100 {
		t.Fatalf("metadata o tamaño de página inesperado: %+v", body)
	}
	if body.Transactions[0].StatementSeq != 101 || body.Transactions[99].StatementSeq != 200 {
		t.Fatalf("la página no conserva el orden del documento: primero=%d último=%d",
			body.Transactions[0].StatementSeq, body.Transactions[99].StatementSeq)
	}
}
