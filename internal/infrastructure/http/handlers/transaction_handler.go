package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	apprec "expense-reconciler-go/internal/application/reconciliation"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/infrastructure/http/dto"
	"expense-reconciler-go/internal/infrastructure/http/middleware"
	"expense-reconciler-go/internal/infrastructure/storage"
)

type TransactionHandler struct {
	Service apprec.IngestionService
	Storage storage.LocalStorage
	Audit   func(ctx context.Context, tenantID, actorID, actorName, action, summary string)
}

type bankStatementRepo interface {
	GetBankStatement(ctx context.Context, tenantID, id string) (*rec.BankStatement, error)
	ListBankStatements(ctx context.Context, tenantID, batchID string) ([]rec.BankStatement, error)
	ListBankStatementTransactions(ctx context.Context, tenantID, statementID string) ([]rec.BankTransaction, error)
}

// ListStatements: estados de cuenta en custodia del lote, con totales del
// documento y agregados importados para comparar. Tenant desde el token.
func (h TransactionHandler) ListStatements(w http.ResponseWriter, r *http.Request) {
	batchID := r.URL.Query().Get("batch_id")
	if batchID == "" {
		WriteJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "falta el lote (batch_id)"})
		return
	}
	if !queryIDValido(w, batchID, "batch_id") {
		return
	}
	repo, ok := h.Service.Repo.(bankStatementRepo)
	if !ok {
		WriteJSON(w, http.StatusOK, []rec.BankStatement{})
		return
	}
	items, err := repo.ListBankStatements(r.Context(), middleware.TenantID(r.Context()), batchID)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, items)
}

// StatementTransactions conserva la respuesta histórica completa cuando no
// se solicitan páginas. La vista puede pedir páginas y siempre conserva el
// orden exacto del documento (statement_seq).
func (h TransactionHandler) StatementTransactions(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	p, paginated, ok := parsePage(w, r, map[string]string{"renglon": ""}, "renglon", "asc")
	if !ok {
		return
	}
	actor := middleware.ActorFrom(r.Context())
	repo, isRepo := h.Service.Repo.(bankStatementRepo)
	if !isRepo {
		WriteError(w, shared.ErrNotFound)
		return
	}
	st, err := repo.GetBankStatement(r.Context(), actor.TenantID, id)
	if err != nil {
		if errors.Is(err, shared.ErrNotFound) && h.Audit != nil {
			h.Audit(r.Context(), actor.TenantID, actor.ID, actor.Name, "acceso_estado_cuenta_no_encontrado",
				fmt.Sprintf("%s intentó ver los movimientos del estado de cuenta %s, que no existe en su empresa; fue rechazado.", actor.Name, id))
		}
		WriteError(w, err)
		return
	}
	var items []rec.BankTransaction
	var total, zeroCount int64
	if paginated {
		type pager interface {
			ListBankStatementTransactionsPage(ctx context.Context, tenantID, statementID string, p shared.PageRequest) ([]rec.BankTransaction, int64, int64, error)
		}
		if pageRepo, isPager := h.Service.Repo.(pager); isPager {
			items, total, zeroCount, err = pageRepo.ListBankStatementTransactionsPage(r.Context(), actor.TenantID, st.ID, p)
		} else {
			items, err = repo.ListBankStatementTransactions(r.Context(), actor.TenantID, st.ID)
			if err == nil {
				total = int64(len(items))
				for _, item := range items {
					if item.AmountCents == 0 {
						zeroCount++
					}
				}
				items, total = slicePage(items, p)
			}
		}
	} else {
		items, err = repo.ListBankStatementTransactions(r.Context(), actor.TenantID, st.ID)
		if err == nil {
			total = int64(len(items))
			for _, item := range items {
				if item.AmountCents == 0 {
					zeroCount++
				}
			}
		}
	}
	if err != nil {
		WriteError(w, err)
		return
	}
	if items == nil {
		items = []rec.BankTransaction{}
	}
	response := map[string]any{"statement": st, "transactions": items, "total": total, "zero_count": zeroCount}
	if paginated {
		response["items"] = items
		response["page"] = p.Page
		response["page_size"] = p.PageSize
		response["total_pages"] = shared.TotalPages(total, p.PageSize)
	}
	WriteJSON(w, http.StatusOK, response)
}

// StatementOriginal sirve el documento original intacto (visor o descarga),
// verificando su SHA-256 contra la custodia. Otra empresa = 404 genérico
// auditado, sin filtrar si existe.
func (h TransactionHandler) StatementOriginal(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	actor := middleware.ActorFrom(r.Context())
	repo, isRepo := h.Service.Repo.(bankStatementRepo)
	if !isRepo {
		WriteError(w, shared.ErrNotFound)
		return
	}
	st, err := repo.GetBankStatement(r.Context(), actor.TenantID, id)
	if err != nil {
		if errors.Is(err, shared.ErrNotFound) && h.Audit != nil {
			h.Audit(r.Context(), actor.TenantID, actor.ID, actor.Name, "acceso_estado_cuenta_no_encontrado",
				fmt.Sprintf("%s intentó ver el estado de cuenta %s, que no existe en su empresa; fue rechazado.", actor.Name, id))
		}
		WriteError(w, err)
		return
	}
	data, err := h.Storage.Read(r.Context(), st.StoragePath)
	if err != nil {
		if errors.Is(err, shared.ErrNotFound) {
			WriteError(w, shared.NotFound("el documento original ya no está en el almacenamiento"))
			return
		}
		WriteError(w, err)
		return
	}
	sum := sha256.Sum256(data)
	if st.SHA256 != "" && hex.EncodeToString(sum[:]) != st.SHA256 {
		if h.Audit != nil {
			h.Audit(r.Context(), actor.TenantID, actor.ID, actor.Name, "estado_cuenta_huella_no_coincide",
				fmt.Sprintf("%s intentó ver el estado de cuenta %s y su huella no coincide con la custodia; no se entregó.", actor.Name, st.FileName))
		}
		WriteError(w, shared.Conflict("el documento guardado no coincide con su huella de custodia; no se entrega hasta revisarlo"))
		return
	}
	mime := "text/csv; charset=utf-8"
	if strings.HasSuffix(strings.ToLower(st.FileName), ".pdf") || st.Mime == "application/pdf" {
		mime = "application/pdf"
	}
	disposition := "inline"
	action := "estado_cuenta_visto"
	verb := "vio"
	if r.URL.Query().Get("download") == "1" {
		disposition = fmt.Sprintf(`attachment; filename="%s"`, storage.SafeName(filepath.Base(st.FileName)))
		action = "estado_cuenta_descargado"
		verb = "descargó"
	}
	if h.Audit != nil {
		h.Audit(r.Context(), actor.TenantID, actor.ID, actor.Name, action,
			fmt.Sprintf("%s %s el documento original del estado de cuenta %s para compararlo contra lo importado.", actor.Name, verb, st.FileName))
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Content-Length", fmt.Sprint(len(data)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (h TransactionHandler) List(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if !queryIDValido(w, q.Get("batch_id"), "batch_id") {
		return
	}
	if len(q.Get("status")) > 40 {
		WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "el filtro de estado es demasiado largo"})
		return
	}
	p, paginated, ok := parsePage(w, r, map[string]string{"documento": "", "fecha": "", "monto": "", "descripcion": "", "estado": ""}, "documento", "asc")
	if !ok {
		return
	}
	if paginated {
		type pager interface {
			ListTransactionsPage(ctx context.Context, tenantID, batchID, status string, p shared.PageRequest) ([]rec.BankTransaction, int64, error)
		}
		repo, isPager := h.Service.Repo.(pager)
		if !isPager {
			WriteError(w, shared.Validation("paginación no disponible"))
			return
		}
		items, total, err := repo.ListTransactionsPage(r.Context(), middleware.TenantID(r.Context()), q.Get("batch_id"), q.Get("status"), p)
		if err != nil {
			WriteError(w, err)
			return
		}
		writePage(w, items, p, total)
		return
	}
	items, err := h.Service.Repo.ListTransactions(r.Context(), middleware.TenantID(r.Context()), q.Get("batch_id"), q.Get("status"))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, items)
}

func (h TransactionHandler) Create(w http.ResponseWriter, r *http.Request) {
	var req dto.TransactionRequest
	if !Decode(w, r, &req) {
		return
	}
	if !queryIDValido(w, req.BatchID, "batch_id") {
		return
	}
	t, err := h.Service.CreateTransaction(r.Context(), middleware.ActorFrom(r.Context()), &rec.BankTransaction{
		BatchID: req.BatchID, TxnDate: req.TxnDate, Description: req.Description,
		Reference: req.Reference, AmountCents: req.AmountCents, BalanceCents: req.BalanceCents,
	})
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, t)
}

func (h TransactionHandler) Import(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			WriteJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "el archivo CSV o PDF supera el límite de 16 MB"})
			return
		}
		WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "no se pudo leer el archivo CSV o PDF"})
		return
	}
	defer func() { _ = r.MultipartForm.RemoveAll() }()
	batchID := r.FormValue("batch_id")
	if batchID == "" {
		WriteJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "falta el lote (batch_id) para importar"})
		return
	}
	if !queryIDValido(w, batchID, "batch_id") {
		return
	}
	var data []byte
	var fileName string
	for _, field := range []string{"file", "files"} {
		fhs := r.MultipartForm.File[field]
		if len(fhs) == 0 {
			continue
		}
		f, err := fhs[0].Open()
		if err != nil {
			WriteError(w, err)
			return
		}
		fileName = fhs[0].Filename
		data, err = io.ReadAll(io.LimitReader(f, (16<<20)+1))
		_ = f.Close()
		if err != nil {
			WriteError(w, err)
			return
		}
		break
	}
	if len(data) > 16<<20 {
		// Nunca importar un estado de cuenta truncado en silencio.
		WriteJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "el archivo CSV o PDF supera el límite de 16 MB"})
		return
	}
	if len(data) == 0 {
		WriteJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "no llegó ningún archivo CSV o PDF"})
		return
	}
	res, err := h.Service.ImportCSV(r.Context(), middleware.ActorFrom(r.Context()), batchID, data, fileName)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, res)
}

func (h TransactionHandler) UpdateStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req dto.TransactionStatusRequest
	if !Decode(w, r, &req) {
		return
	}
	if req.Status != "ignorado" && req.Status != "sin_conciliar" {
		WriteError(w, shared.Validation("el estado debe ser ignorado o sin_conciliar"))
		return
	}
	actor := middleware.ActorFrom(r.Context())
	existing, err := h.Service.Repo.GetTransaction(r.Context(), actor.TenantID, id)
	if err != nil {
		WriteError(w, err)
		return
	}
	if existing.Status == "conciliado" && req.Status == "ignorado" {
		WriteError(w, shared.Conflict("ese movimiento ya está conciliado; deshaz la conciliación antes de ignorarlo"))
		return
	}
	if err := h.Service.Repo.UpdateTransactionStatus(r.Context(), actor.TenantID, existing.ID, req.Status); err != nil {
		WriteError(w, err)
		return
	}
	if h.Audit != nil {
		verb := "marcó como ignorado"
		if req.Status == "sin_conciliar" {
			verb = "volvió a dejar por conciliar"
		}
		h.Audit(r.Context(), actor.TenantID, actor.ID, actor.Name, "movimiento_estado",
			fmt.Sprintf("%s %s el movimiento %s por %s.", actor.Name, verb, existing.Description, shared.Cents(existing.AmountCents)))
	}
	updated, err := h.Service.Repo.GetTransaction(r.Context(), actor.TenantID, existing.ID)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, updated)
}

// MissingReceipts devuelve cargos bancarios sin comprobante con más de N días
// de antigüedad (por defecto 3) para recordatorios en app o webhook.
func (h TransactionHandler) MissingReceipts(w http.ResponseWriter, r *http.Request) {
	days := 3
	if raw := strings.TrimSpace(r.URL.Query().Get("days")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 && n <= 365 {
			days = n
		}
	}
	batchID := strings.TrimSpace(r.URL.Query().Get("batch_id"))
	items, err := h.Service.Repo.ListTransactions(r.Context(), middleware.TenantID(r.Context()), batchID, "")
	if err != nil {
		WriteError(w, err)
		return
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -days)
	type reminder struct {
		ID          string `json:"id"`
		BatchID     string `json:"batch_id"`
		Description string `json:"description"`
		AmountCents int64  `json:"amount_cents"`
		OccurredAt  string `json:"occurred_at"`
		DaysPending int    `json:"days_pending"`
	}
	out := []reminder{}
	now := time.Now().UTC()
	for _, tx := range items {
		if tx.AmountCents >= 0 {
			continue // solo cargos/egresos
		}
		if tx.Status == "conciliado" || tx.Status == "matched" || tx.Status == "ignorado" {
			continue
		}
		txnTime, err := time.Parse("2006-01-02", tx.TxnDate)
		if err != nil || txnTime.After(cutoff) {
			continue
		}
		dp := int(now.Sub(txnTime).Hours() / 24)
		out = append(out, reminder{
			ID:          tx.ID,
			BatchID:     tx.BatchID,
			Description: tx.Description,
			AmountCents: tx.AmountCents,
			OccurredAt:  tx.TxnDate,
			DaysPending: dp,
		})
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"days_threshold": days,
		"count":          len(out),
		"items":          out,
	})
}
