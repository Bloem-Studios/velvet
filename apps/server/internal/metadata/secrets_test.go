package metadata_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/metadata"
)

func TestEnvironmentSecretResolverAllowsOnlyMetadataReferences(t *testing.T) {
	t.Setenv("VELVET_METADATA_FIXTURE", "  provider-secret  ")
	t.Setenv("DATABASE_PASSWORD", "must-not-be-readable")
	resolver := metadata.EnvironmentSecretResolver{}
	secret, err := resolver.Resolve(context.Background(), "VELVET_METADATA_FIXTURE")
	if err != nil || secret != "provider-secret" {
		t.Fatalf("resolve scoped metadata secret: %q, %v", secret, err)
	}
	if _, err := resolver.Resolve(context.Background(), "DATABASE_PASSWORD"); !errors.Is(err, metadata.ErrSecretUnavailable) {
		t.Fatalf("metadata provider could read an arbitrary environment secret: %v", err)
	}
	if metadata.ValidEnvironmentSecretReference("DATABASE_PASSWORD") ||
		!metadata.ValidEnvironmentSecretReference("VELVET_METADATA_FIXTURE") {
		t.Fatal("metadata secret reference validation diverged from resolution")
	}
}
