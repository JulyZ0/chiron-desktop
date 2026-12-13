package db

import (
	"context"
	"testing"
)

func TestTenantContextRoundTrip(t *testing.T) {
	ctx := WithTenant(context.Background(), "7")
	if got := TenantFromContext(ctx); got != "7" {
		t.Fatalf("TenantFromContext=%q", got)
	}
	if got := TenantFromContext(context.Background()); got != "" {
		t.Fatalf("空 context 应返回空串，实际 %q", got)
	}
}
