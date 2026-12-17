package audit

import "time"

type Log struct {
	ID        string    `json:"id"`
	TenantID  string    `json:"tenant_id"`
	ActorID   string    `json:"actor_id"`
	ActorName string    `json:"actor_name"`
	Action    string    `json:"action"`
	Summary   string    `json:"summary"`
	IPAddress string    `json:"ip_address,omitempty"`
	EntryHash string    `json:"entry_hash,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}
