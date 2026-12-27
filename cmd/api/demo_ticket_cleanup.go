package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"expense-reconciler-go/configs"
	"expense-reconciler-go/internal/infrastructure/postgres"
	"expense-reconciler-go/internal/infrastructure/storage"
)

const demoRFC = "DEM010101AAA"

func runDemoTicketCleanup(ctx context.Context, cfg configs.Config, dryRun bool) error {
	if !cfg.DemoAllowed() || !cfg.SeedDemo {
		return fmt.Errorf("limpieza cancelada: requiere APP_ENV=local o test y SEED_DEMO=true")
	}
	pool, err := postgres.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("no se pudo conectar a la base de datos: %w", err)
	}
	defer pool.Close()

	if !dryRun {
		if err := os.MkdirAll(cfg.FileStorageDir, 0o750); err != nil {
			return fmt.Errorf("no se pudo preparar la custodia local: %w", err)
		}
	}
	return clearDemoTickets(ctx, pool, storage.LocalStorage{Dir: cfg.FileStorageDir}, dryRun)
}

type demoTicket struct {
	id          string
	storagePath string
}

func clearDemoTickets(ctx context.Context, pool *pgxpool.Pool, store storage.LocalStorage, dryRun bool) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	lock := ""
	if !dryRun {
		lock = " FOR UPDATE"
	}
	var tenantID, tenantName string
	if err := tx.QueryRow(ctx, `SELECT id::text, name FROM tenants WHERE rfc=$1`+lock, demoRFC).Scan(&tenantID, &tenantName); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("no existe la empresa Demo (%s); no se borró nada", demoRFC)
		}
		return err
	}
	if !strings.Contains(strings.ToLower(tenantName), "demo") {
		return fmt.Errorf("la empresa con RFC de Demo no se identifica como Demo; no se borró nada")
	}
	var safeUsers bool
	if err := tx.QueryRow(ctx, `
		SELECT
			COUNT(DISTINCT lower(email)) FILTER (
				WHERE lower(email) IN ('admin@demo.local','contador@demo.local','digitalizador@demo.local')
			) = 3
			AND COUNT(*) FILTER (WHERE lower(email) NOT LIKE '%@demo.local') = 0
		FROM users WHERE tenant_id=$1`, tenantID).Scan(&safeUsers); err != nil {
		return err
	}
	if !safeUsers {
		return fmt.Errorf("la empresa Demo tiene usuarios incompletos o ajenos a @demo.local; no se borró nada")
	}

	var tickets, files, otherDocuments, transactions, statements int64
	if err := tx.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE kind='ticket'),
			COUNT(*) FILTER (WHERE kind='ticket' AND storage_path<>''),
			COUNT(*) FILTER (WHERE kind<>'ticket')
		FROM documents WHERE tenant_id=$1`, tenantID).Scan(&tickets, &files, &otherDocuments); err != nil {
		return err
	}
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM bank_transactions WHERE tenant_id=$1`, tenantID).Scan(&transactions); err != nil {
		return err
	}
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM bank_statements WHERE tenant_id=$1`, tenantID).Scan(&statements); err != nil {
		return err
	}
	if dryRun {
		fmt.Printf("Empresa: %s. Tickets a borrar: %d; archivos originales registrados: %d.\n", tenantName, tickets, files)
		fmt.Printf("Se conservarían: %d otros comprobantes, %d movimientos y %d estados de cuenta.\n", otherDocuments, transactions, statements)
		return tx.Commit(ctx)
	}

	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE cleanup_ticket_ids(id uuid PRIMARY KEY) ON COMMIT DROP`); err != nil {
		return err
	}
	query := `SELECT id::text, storage_path FROM documents WHERE tenant_id=$1 AND kind='ticket' ORDER BY id FOR UPDATE`
	rows, err := tx.Query(ctx, query, tenantID)
	if err != nil {
		return err
	}
	var selected []demoTicket
	seenPaths := make(map[string]struct{})
	for rows.Next() {
		var ticket demoTicket
		if err := rows.Scan(&ticket.id, &ticket.storagePath); err != nil {
			rows.Close()
			return err
		}
		selected = append(selected, ticket)
		if ticket.storagePath != "" {
			seenPaths[ticket.storagePath] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if int64(len(selected)) != tickets {
		return fmt.Errorf("los tickets cambiaron durante la revisión; no se borró nada")
	}
	if len(selected) == 0 {
		fmt.Println("La empresa Demo no tiene tickets para borrar.")
		return tx.Commit(ctx)
	}
	for _, ticket := range selected {
		if _, err := tx.Exec(ctx, `INSERT INTO cleanup_ticket_ids(id) VALUES($1)`, ticket.id); err != nil {
			return err
		}
	}

	var blocked bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM documents d
			JOIN batches b ON b.id=d.batch_id
			LEFT JOIN accounting_periods p
			  ON p.tenant_id=b.tenant_id AND p.period_year=b.period_year AND p.period_month=b.period_month
			WHERE d.tenant_id=$1 AND d.kind='ticket'
			  AND (b.status='cerrado' OR p.status='cerrado')
		)`, tenantID).Scan(&blocked); err != nil {
		return err
	}
	if blocked {
		return fmt.Errorf("hay tickets en un lote o periodo cerrado; no se modificó ningún dato")
	}
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM documents d
			WHERE d.tenant_id=$1 AND d.kind<>'ticket'
			  AND d.duplicate_of IN (SELECT id FROM cleanup_ticket_ids)
		)`, tenantID).Scan(&blocked); err != nil {
		return err
	}
	if blocked {
		return fmt.Errorf("un comprobante que no es ticket depende de un ticket como duplicado; no se borró ningún dato")
	}

	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE cleanup_adjustment_ids(id uuid PRIMARY KEY) ON COMMIT DROP`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO cleanup_adjustment_ids(id)
		SELECT id FROM period_adjustments
		WHERE tenant_id=$1 AND document_id IN (SELECT id FROM cleanup_ticket_ids)`, tenantID); err != nil {
		return err
	}
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM period_adjustments child
			JOIN cleanup_adjustment_ids parent ON parent.id=child.original_adjustment_id
			WHERE child.id NOT IN (SELECT id FROM cleanup_adjustment_ids)
		)`).Scan(&blocked); err != nil {
		return err
	}
	if blocked {
		return fmt.Errorf("un reverso de otro comprobante depende de un ticket; no se borró ningún dato")
	}
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE cleanup_transaction_ids(id uuid PRIMARY KEY) ON COMMIT DROP`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO cleanup_transaction_ids(id)
		SELECT DISTINCT bank_transaction_id FROM matches
		WHERE tenant_id=$1 AND document_id IN (SELECT id FROM cleanup_ticket_ids)
		ON CONFLICT DO NOTHING`, tenantID); err != nil {
		return err
	}

	cleanupStatements := []string{
		`DELETE FROM duplicate_reviews
		 WHERE tenant_id=$1
		   AND (document_id IN (SELECT id FROM cleanup_ticket_ids)
		     OR original_document_id IN (SELECT id FROM cleanup_ticket_ids))`,
		`UPDATE period_adjustments SET original_adjustment_id=NULL
		 WHERE tenant_id=$1 AND id IN (SELECT id FROM cleanup_adjustment_ids)`,
		`DELETE FROM period_adjustments
		 WHERE tenant_id=$1 AND id IN (SELECT id FROM cleanup_adjustment_ids)`,
		`DELETE FROM matches
		 WHERE tenant_id=$1 AND document_id IN (SELECT id FROM cleanup_ticket_ids)`,
		`UPDATE documents SET duplicate_of=NULL
		 WHERE tenant_id=$1 AND id IN (SELECT id FROM cleanup_ticket_ids)`,
		`DELETE FROM documents
		 WHERE tenant_id=$1 AND kind='ticket' AND id IN (SELECT id FROM cleanup_ticket_ids)`,
		`UPDATE bank_transactions txn SET status='sin_conciliar'
		 WHERE txn.tenant_id=$1 AND txn.status='conciliado'
		   AND txn.id IN (SELECT id FROM cleanup_transaction_ids)
		   AND NOT EXISTS (SELECT 1 FROM matches m WHERE m.bank_transaction_id=txn.id)`,
	}
	for _, statement := range cleanupStatements {
		if _, err := tx.Exec(ctx, statement, tenantID); err != nil {
			return fmt.Errorf("no se pudo limpiar la operación de tickets: %w", err)
		}
	}

	staged := make([]storage.StagedFile, 0, len(seenPaths))
	missingFiles := 0
	for path := range seenPaths {
		file, exists, err := store.StageDelete(ctx, path)
		if err != nil {
			restoreErr := restoreStagedFiles(store, staged)
			return errors.Join(fmt.Errorf("no se pudo apartar un original; la base de datos no se confirmó"), err, restoreErr)
		}
		if exists {
			staged = append(staged, file)
		} else {
			missingFiles++
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("resultado de la confirmación incierto; los originales apartados se conservaron en cuarentena local: %w", err)
	}
	var finalizeErr error
	for _, file := range staged {
		finalizeErr = errors.Join(finalizeErr, file.Finalize())
	}
	if finalizeErr != nil {
		return fmt.Errorf("se borraron %d tickets, pero no se pudieron finalizar todos los originales apartados: %w", len(selected), finalizeErr)
	}
	fmt.Printf("Listo: se borraron %d tickets y %d originales. Se conservaron %d otros comprobantes, %d movimientos y %d estados de cuenta.\n",
		len(selected), len(staged), otherDocuments, transactions, statements)
	if missingFiles > 0 {
		fmt.Printf("Aviso: %d originales ya no estaban en la custodia.\n", missingFiles)
	}
	return nil
}

func restoreStagedFiles(store storage.LocalStorage, files []storage.StagedFile) error {
	var restoreErr error
	for i := len(files) - 1; i >= 0; i-- {
		restoreErr = errors.Join(restoreErr, store.Restore(files[i]))
	}
	return restoreErr
}
