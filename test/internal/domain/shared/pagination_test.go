package shared_test

import (
	"testing"

	"expense-reconciler-go/internal/domain/shared"
)

func TestPageRequestOffset(t *testing.T) {
	p := shared.PageRequest{Page: 3, PageSize: 10}.Normalize()
	if p.Offset() != 20 {
		t.Fatalf("offset=%d", p.Offset())
	}
}
