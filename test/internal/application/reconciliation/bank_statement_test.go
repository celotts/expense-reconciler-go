package reconciliation_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	appreconciliation "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
)

type fakeStatementRepo struct {
	rec.Repository
	batch *rec.Batch
	stmt  *rec.BankStatement
	txns  []rec.BankTransaction
}

func (f *fakeStatementRepo) GetBatch(_ context.Context, _, _ string) (*rec.Batch, error) {
	return f.batch, nil
}
func (f *fakeStatementRepo) TransactionRowExists(_ context.Context, _, _, hash string) (bool, error) {
	for _, t := range f.txns {
		if t.RowHash == hash {
			return true, nil
		}
	}
	return false, nil
}
func (f *fakeStatementRepo) CreateTransaction(_ context.Context, t *rec.BankTransaction) error {
	f.txns = append(f.txns, *t)
	return nil
}
func (f *fakeStatementRepo) CreateBankStatement(_ context.Context, st *rec.BankStatement) error {
	cp := *st
	f.stmt = &cp
	return nil
}
func (f *fakeStatementRepo) UpdateBankStatementImport(_ context.Context, st *rec.BankStatement) error {
	cp := *st
	f.stmt = &cp
	return nil
}
func (f *fakeStatementRepo) FindBankStatementBySHA(_ context.Context, _, _, sha string) (*rec.BankStatement, error) {
	if f.stmt != nil && f.stmt.SHA256 == sha {
		cp := *f.stmt
		// Agregados ligados como los calcularía Postgres.
		cp.LinkedCount = len(f.txns)
		for _, t := range f.txns {
			cp.LinkedNetCents += t.AmountCents
			if t.AmountCents >= 0 {
				cp.LinkedCreditsCents += t.AmountCents
			} else {
				cp.LinkedDebitsCents += -t.AmountCents
			}
		}
		return &cp, nil
	}
	return nil, nil
}
func (f *fakeStatementRepo) GetBankStatement(ctx context.Context, tenantID, _ string) (*rec.BankStatement, error) {
	if f.stmt == nil || f.stmt.TenantID != tenantID {
		return nil, nil
	}
	return f.FindBankStatementBySHA(ctx, tenantID, f.stmt.BatchID, f.stmt.SHA256)
}
func (f *fakeStatementRepo) LinkTransactionStatement(_ context.Context, _, _, hash, statementID string, statementSeq int) error {
	for i := range f.txns {
		if f.txns[i].RowHash == hash && (f.txns[i].StatementID == "" || f.txns[i].StatementID == statementID) {
			f.txns[i].StatementID = statementID
			// Igual que el repo: la posición se actualiza al reimportar.
			f.txns[i].StatementSeq = statementSeq
		}
	}
	return nil
}
func (f *fakeStatementRepo) ListBankStatementTransactions(_ context.Context, tenantID, statementID string) ([]rec.BankTransaction, error) {
	var out []rec.BankTransaction
	for _, t := range f.txns {
		if t.TenantID == tenantID && t.StatementID == statementID {
			out = append(out, t)
		}
	}
	return out, nil
}
func (f *fakeStatementRepo) RefreshTransactionFromStatement(_ context.Context, tenantID, statementID, txnID, description, reference, rowHash, status string) error {
	for i := range f.txns {
		if f.txns[i].TenantID == tenantID && f.txns[i].StatementID == statementID && f.txns[i].ID == txnID {
			f.txns[i].Description = description
			f.txns[i].Reference = reference
			f.txns[i].RowHash = rowHash
			if f.txns[i].Status != "conciliado" {
				f.txns[i].Status = status
			}
		}
	}
	return nil
}
func (f *fakeStatementRepo) ListBankStatements(_ context.Context, _, _ string) ([]rec.BankStatement, error) {
	if f.stmt == nil {
		return nil, nil
	}
	return []rec.BankStatement{*f.stmt}, nil
}

// fakeStorage único del paquete: sirve para todos los usos de las pruebas.
// data: contenido fijo que Read devuelve para cualquier ruta (reproceso).
// saved: archivos guardados por Save, leídos por ruta (estados de cuenta).
type fakeStorage struct {
	data  []byte
	saved map[string][]byte
}

func (f *fakeStorage) Save(_ context.Context, tenantID, batchID, docID, name string, data []byte) (string, error) {
	if f.saved == nil {
		f.saved = map[string][]byte{}
	}
	path := tenantID + "/" + batchID + "/" + docID + "-" + name
	cp := make([]byte, len(data))
	copy(cp, data)
	f.saved[path] = cp
	return path, nil
}
func (f *fakeStorage) Read(_ context.Context, path string) ([]byte, error) {
	if data, ok := f.saved[path]; ok {
		return data, nil
	}
	return f.data, nil
}
func (f *fakeStorage) Delete(_ context.Context, path string) error {
	delete(f.saved, path)
	return nil
}

func TestImportGuardaOriginalYCompara(t *testing.T) {
	repo := &fakeStatementRepo{batch: &rec.Batch{ID: "b1", TenantID: "t1", Folio: "LOT-1", Status: "abierto"}}
	store := &fakeStorage{}
	var audits []string
	svc := appreconciliation.IngestionService{Repo: repo, Storage: store,
		Audit: func(_ context.Context, _, _, _, action, _ string) { audits = append(audits, action) }}
	actor := appreconciliation.Actor{ID: "u1", TenantID: "t1", Name: "Admin Demo", Role: "admin"}
	csvData := []byte("Fecha,Descripcion,Cargo,Abono,Saldo\n15/01/2026,PAGO,1160.00,,8840.00\n16/01/2026,DEPOSITO,,5000.00,13840.00\n")

	res, err := svc.ImportCSV(context.Background(), actor, "b1", csvData, "estado-enero.csv")
	if err != nil {
		t.Fatal(err)
	}
	if res.Imported != 2 || res.Statement == nil {
		t.Fatalf("res=%+v", res)
	}
	st := res.Statement
	sum := sha256.Sum256(csvData)
	if st.SHA256 != hex.EncodeToString(sum[:]) || st.FileName != "estado-enero.csv" || st.Status != "importado" {
		t.Fatalf("custodia: %+v", st)
	}
	saved := store.saved[repo.stmt.StoragePath]
	if string(saved) != string(csvData) {
		t.Fatal("el original no quedó byte por byte")
	}
	// Comparación documento vs importado.
	if st.ParsedCount != 2 || st.CreditsCents != 500000 || st.DebitsCents != 116000 || st.NetCents != 384000 {
		t.Fatalf("totales documento: %+v", st)
	}
	if st.OpeningBalanceCents == nil || *st.OpeningBalanceCents != 1000000 ||
		st.ClosingBalanceCents == nil || *st.ClosingBalanceCents != 1384000 ||
		st.BalanceDifferenceCents == nil || *st.BalanceDifferenceCents != 0 {
		t.Fatalf("cadena de saldos: %+v", st)
	}
	if st.LinkedCount != 2 || st.LinkedNetCents != st.NetCents {
		t.Fatalf("ligados: %+v", st)
	}
	for i, txn := range repo.txns {
		if txn.StatementID != st.ID {
			t.Fatalf("movimiento sin ligar al documento: %+v", txn)
		}
		if txn.StatementSeq != i+1 {
			t.Fatalf("posición en el documento: %+v, esperaba %d", txn, i+1)
		}
	}
	// Reimportar el mismo archivo reusa la custodia y marca duplicados.
	res2, err := svc.ImportCSV(context.Background(), actor, "b1", csvData, "estado-enero.csv")
	if err != nil {
		t.Fatal(err)
	}
	if res2.Imported != 0 || res2.Duplicates != 2 || res2.Statement == nil || res2.Statement.ID != st.ID {
		t.Fatalf("reimport: %+v", res2)
	}
	if !strings.Contains(strings.Join(audits, ","), "banco_importado") {
		t.Fatalf("auditoría: %v", audits)
	}
}

// El listado sigue el orden del documento aunque el banco liste del más
// reciente al más antiguo, y reimportar liga los ya importados sin duplicar.
func TestReimportarLigaOrdenDelDocumento(t *testing.T) {
	b1, b2 := int64(1384000), int64(884000)
	repo := &fakeStatementRepo{batch: &rec.Batch{ID: "b1", TenantID: "t1", Folio: "LOT-1", Status: "abierto"},
		txns: []rec.BankTransaction{
			// Posiciones viejas invertidas: al reimportar deben corregirse.
			{ID: "x1", TenantID: "t1", BatchID: "b1", TxnDate: "2026-01-16", Description: "DEPOSITO", AmountCents: 500000, BalanceCents: &b1, StatementSeq: 2,
				RowHash: appreconciliation.RowHash("b1", "2026-01-16", "DEPOSITO", "", 500000, &b1)},
			{ID: "x2", TenantID: "t1", BatchID: "b1", TxnDate: "2026-01-15", Description: "PAGO", AmountCents: -116000, BalanceCents: &b2, StatementSeq: 1,
				RowHash: appreconciliation.RowHash("b1", "2026-01-15", "PAGO", "", -116000, &b2)},
		}}
	svc := appreconciliation.IngestionService{Repo: repo, Storage: &fakeStorage{}}
	actor := appreconciliation.Actor{ID: "u1", TenantID: "t1", Name: "Admin Demo", Role: "admin"}
	csvData := []byte("Fecha,Descripcion,Cargo,Abono,Saldo\n16/01/2026,DEPOSITO,,5000.00,13840.00\n15/01/2026,PAGO,1160.00,,8840.00\n")
	res, err := svc.ImportCSV(context.Background(), actor, "b1", csvData, "estado.csv")
	if err != nil {
		t.Fatal(err)
	}
	if res.Imported != 0 || res.Duplicates != 2 || len(repo.txns) != 2 {
		t.Fatalf("res=%+v txns=%d", res, len(repo.txns))
	}
	if repo.txns[0].StatementSeq != 1 || repo.txns[1].StatementSeq != 2 {
		t.Fatalf("orden del documento no ligado: %+v", repo.txns)
	}
	if repo.txns[0].StatementID == "" || repo.txns[0].StatementID != repo.txns[1].StatementID {
		t.Fatalf("sin ligar al documento: %+v", repo.txns)
	}
}

func TestSummarizeDetectaDiferenciaDeSaldo(t *testing.T) {
	b1, b2 := int64(90000), int64(99900)
	st := &rec.BankStatement{}
	appreconciliation.SummarizeBankStatement(st, []rec.BankTransaction{
		{TxnDate: "2026-01-15", AmountCents: -10000, BalanceCents: &b1},
		{TxnDate: "2026-01-16", AmountCents: 5000, BalanceCents: &b2},
	})
	if st.BalanceDifferenceCents == nil || *st.BalanceDifferenceCents == 0 {
		t.Fatalf("debió detectar diferencia: %+v", st)
	}
}

// Reimportar el mismo documento tras una mejora del lector (concepto y
// detalle separados) no duplica: reconoce el renglón por posición y
// refresca la descripción para que coincida con el PDF.
func TestReimportarRefrescaDescripcionSinDuplicar(t *testing.T) {
	repo := &fakeStatementRepo{batch: &rec.Batch{ID: "b1", TenantID: "t1", Folio: "LOT-1", Status: "abierto"}}
	svc := appreconciliation.IngestionService{Repo: repo, Storage: &fakeStorage{}}
	actor := appreconciliation.Actor{ID: "u1", TenantID: "t1", Name: "Admin Demo", Role: "admin"}
	csvData := []byte("Fecha,Descripcion,Referencia,Cargo,Abono,Saldo\n15/01/2026,PAGO,REF-1,1160.00,,8840.00\n")
	if _, err := svc.ImportCSV(context.Background(), actor, "b1", csvData, "estado.csv"); err != nil {
		t.Fatal(err)
	}
	// Simula la descripción vieja concatenada de una versión anterior.
	repo.txns[0].Description = "PAGO REF-1 DETALLE VIEJO"
	repo.txns[0].Reference = ""
	repo.txns[0].RowHash = "hash-viejo"
	res, err := svc.ImportCSV(context.Background(), actor, "b1", csvData, "estado.csv")
	if err != nil {
		t.Fatal(err)
	}
	if res.Imported != 0 || res.Duplicates != 1 || len(repo.txns) != 1 {
		t.Fatalf("res=%+v txns=%d", res, len(repo.txns))
	}
	if repo.txns[0].Description != "PAGO" || repo.txns[0].Reference != "REF-1" {
		t.Fatalf("descripción no refrescada: %+v", repo.txns[0])
	}
}
