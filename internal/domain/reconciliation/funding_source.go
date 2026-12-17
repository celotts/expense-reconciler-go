package reconciliation

import "time"

type FundingSource struct {
	ID                  string `json:"id"`
	TenantID            string `json:"tenant_id"`
	Name                string `json:"name"`
	Type                string `json:"type"`
	Bank                string `json:"bank"`
	Last4               string `json:"last4"`
	Currency            string `json:"currency"`
	OpeningBalanceCents int64  `json:"opening_balance_cents"`
	FixedFundCents      int64  `json:"fixed_fund_cents"` // fondo fijo de caja chica
	// Calculados (no se guardan): caja chica / reembolsos
	BalanceCents      int64     `json:"balance_cents"`
	ComprobadoCents   int64     `json:"comprobado_cents"`
	PorComprobarCents int64     `json:"por_comprobar_cents"`
	PorReponerCents   int64     `json:"por_reponer_cents"`
	Active            bool      `json:"active"`
	CreatedAt         time.Time `json:"created_at"`
}

func ValidFundingType(t string) bool { return t == "banco" || t == "caja_chica" || t == "tarjeta" }
