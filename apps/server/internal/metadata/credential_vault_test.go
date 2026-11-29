package metadata_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/metadata"
)

type credentialRepositoryStub struct{ nonce, ciphertext, host string }

func (repository *credentialRepositoryStub) GetMetadataProviderCredential(context.Context, string) (string, string, string, error) {
	return repository.nonce, repository.ciphertext, repository.host, nil
}

func TestCredentialVaultEncryptsAndResolvesStoredProviderKeys(t *testing.T) {
	repository := &credentialRepositoryStub{}
	vault, err := metadata.NewCredentialVault(repository, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("create credential vault: %v", err)
	}
	repository.nonce, repository.ciphertext, err = vault.Seal("provider-api-key")
	if err != nil {
		t.Fatalf("seal provider key: %v", err)
	}
	if repository.ciphertext == "provider-api-key" {
		t.Fatal("provider key was stored as plaintext")
	}
	resolved, err := vault.Resolve(context.Background(), "stored:00000000-0000-4000-8000-000000000001")
	if err != nil || resolved != "provider-api-key" {
		t.Fatalf("resolve provider key: %q %v", resolved, err)
	}
}

func TestCredentialVaultRefusesEndpointHostMismatch(t *testing.T) {
	repository := &credentialRepositoryStub{host: "provider.example"}
	vault, err := metadata.NewCredentialVault(repository, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("create vault: %v", err)
	}
	reference := "stored:00000000-0000-4000-8000-000000000001"
	repository.nonce, repository.ciphertext, err = vault.SealForReferenceAndHost(reference, repository.host, "provider-api-key")
	if err != nil {
		t.Fatalf("seal provider key: %v", err)
	}
	if _, err := vault.ResolveForProvider(context.Background(), reference, "https://other.example/graphql"); !errors.Is(err, metadata.ErrSecretUnavailable) {
		t.Fatalf("resolve mismatched endpoint error = %v, want unavailable", err)
	}
	resolved, err := vault.ResolveForProvider(context.Background(), reference, "https://provider.example/graphql")
	if err != nil || resolved != "provider-api-key" {
		t.Fatalf("resolve matching endpoint: %q %v", resolved, err)
	}
}

func TestCredentialVaultRejectsSwappedV2Ciphertext(t *testing.T) {
	repository := &credentialRepositoryStub{host: "provider.example"}
	vault, err := metadata.NewCredentialVault(repository, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("create vault: %v", err)
	}
	referenceA := "stored:00000000-0000-4000-8000-000000000001"
	referenceB := "stored:00000000-0000-4000-8000-000000000002"
	repository.nonce, repository.ciphertext, err = vault.SealForReferenceAndHost(referenceA, repository.host, "provider-api-key")
	if err != nil {
		t.Fatalf("seal provider key: %v", err)
	}
	if !strings.HasPrefix(repository.ciphertext, "v2:") {
		t.Fatalf("ciphertext format = %q, want v2 prefix", repository.ciphertext)
	}
	if _, err := vault.Resolve(context.Background(), referenceB); !errors.Is(err, metadata.ErrSecretUnavailable) {
		t.Fatalf("resolve swapped ciphertext error = %v, want unavailable", err)
	}
	resolved, err := vault.Resolve(context.Background(), referenceA)
	if err != nil || resolved != "provider-api-key" {
		t.Fatalf("resolve bound ciphertext: %q %v", resolved, err)
	}
}
