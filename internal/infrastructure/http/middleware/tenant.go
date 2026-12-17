package middleware

import (
	"context"

	apprec "expense-reconciler-go/internal/application/reconciliation"
)

// ActorFrom builds the acting user exclusively from the JWT claims.
// The tenant id never comes from the client.
func ActorFrom(ctx context.Context) apprec.Actor {
	c := ClaimsFrom(ctx)
	if c == nil {
		return apprec.Actor{}
	}
	return apprec.Actor{ID: c.Subject, Name: c.Name, TenantID: c.TenantID, Role: c.Role}
}

func TenantID(ctx context.Context) string {
	c := ClaimsFrom(ctx)
	if c == nil {
		return ""
	}
	return c.TenantID
}
