package metadata

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"
)

var metadataSecretReference = regexp.MustCompile(`^VELVET_METADATA_[A-Z0-9_]{1,170}$`)

var ErrSecretUnavailable = errors.New("metadata provider secret is unavailable")

type EnvironmentSecretResolver struct{}

type StoredCredentialRepository interface {
	GetMetadataProviderCredential(context.Context, string) (string, string, string, error)
}

type CredentialVault struct {
	repository  StoredCredentialRepository
	key         []byte
	environment EnvironmentSecretResolver
}

func NewCredentialVault(repository StoredCredentialRepository, key []byte) (*CredentialVault, error) {
	if repository == nil || (len(key) != 0 && len(key) != 32) {
		return nil, fmt.Errorf("invalid metadata credential vault configuration")
	}
	return &CredentialVault{repository: repository, key: append([]byte(nil), key...)}, nil
}

// Seal preserves the legacy format for callers that do not yet know the provider reference.
// New stored credentials must use SealForReference.
func (vault *CredentialVault) Seal(value string) (string, string, error) {
	return vault.seal(value, nil, "")
}

// SealForReference seals a credential with its stored provider reference as AEAD additional data.
// New writes should use SealForReferenceAndHost to also bind the configured endpoint host.
func (vault *CredentialVault) SealForReference(reference, value string) (string, string, error) {
	if !validStoredReference(reference) {
		return "", "", ErrSecretUnavailable
	}
	return vault.seal(value, []byte(strings.TrimSpace(reference)), "v2:")
}

// SealForReferenceAndHost seals a credential with its provider reference and endpoint host as AEAD additional data.
func (vault *CredentialVault) SealForReferenceAndHost(reference, host, value string) (string, string, error) {
	if !validStoredReference(reference) || strings.TrimSpace(host) == "" {
		return "", "", ErrSecretUnavailable
	}
	return vault.seal(value, credentialAdditionalData(reference, host), "v2:")
}

func validStoredReference(reference string) bool {
	reference = strings.TrimSpace(reference)
	return strings.HasPrefix(reference, "stored:") && len(reference) == len("stored:")+36
}

func credentialAdditionalData(reference, host string) []byte {
	return []byte(strings.TrimSpace(reference) + "\x00" + strings.ToLower(strings.TrimSpace(host)))
}

func credentialEndpointHost(endpoint string) string {
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil {
		return ""
	}
	return strings.ToLower(parsed.Hostname())
}

func (vault *CredentialVault) seal(value string, additionalData []byte, prefix string) (string, string, error) {
	value = strings.TrimSpace(value)
	if len(vault.key) != 32 || value == "" || len(value) > 4096 {
		return "", "", ErrSecretUnavailable
	}
	block, err := aes.NewCipher(vault.key)
	if err != nil {
		return "", "", ErrSecretUnavailable
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", "", ErrSecretUnavailable
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", "", ErrSecretUnavailable
	}
	ciphertext := gcm.Seal(nil, nonce, []byte(value), additionalData)
	return base64.RawURLEncoding.EncodeToString(nonce), prefix + base64.RawURLEncoding.EncodeToString(ciphertext), nil
}

func (vault *CredentialVault) Resolve(ctx context.Context, reference string) (string, error) {
	return vault.resolve(ctx, reference, "")
}

// ResolveForProvider refuses to resolve a stored credential when its bound endpoint host differs.
func (vault *CredentialVault) ResolveForProvider(ctx context.Context, reference, endpoint string) (string, error) {
	return vault.resolve(ctx, reference, endpoint)
}

func (vault *CredentialVault) resolve(ctx context.Context, reference, endpoint string) (string, error) {
	reference = strings.TrimSpace(reference)
	if !strings.HasPrefix(reference, "stored:") {
		return vault.environment.Resolve(ctx, reference)
	}
	if len(vault.key) != 32 || !validStoredReference(reference) {
		return "", ErrSecretUnavailable
	}
	nonceValue, ciphertextValue, boundHost, err := vault.repository.GetMetadataProviderCredential(ctx, reference)
	if err != nil {
		return "", ErrSecretUnavailable
	}
	host := strings.ToLower(strings.TrimSpace(boundHost))
	if endpoint != "" && host != credentialEndpointHost(endpoint) {
		return "", ErrSecretUnavailable
	}
	return vault.open(reference, host, nonceValue, ciphertextValue)
}

// ReencryptLegacyCredential re-seals a legacy ciphertext with its row reference and endpoint host.
func (vault *CredentialVault) ReencryptLegacyCredential(reference, host, nonceValue, ciphertextValue string) (string, string, error) {
	if strings.HasPrefix(ciphertextValue, "v2:") {
		return nonceValue, ciphertextValue, nil
	}
	plaintext, err := vault.open(reference, "", nonceValue, ciphertextValue)
	if err != nil {
		return "", "", err
	}
	return vault.SealForReferenceAndHost(reference, host, plaintext)
}

func (vault *CredentialVault) open(reference, host, nonceValue, ciphertextValue string) (string, error) {
	nonce, err := base64.RawURLEncoding.DecodeString(nonceValue)
	if err != nil {
		return "", ErrSecretUnavailable
	}
	isV2 := strings.HasPrefix(ciphertextValue, "v2:")
	additionalData := []byte(nil)
	if isV2 {
		ciphertextValue = strings.TrimPrefix(ciphertextValue, "v2:")
		additionalData = credentialAdditionalData(reference, host)
	}
	ciphertext, err := base64.RawURLEncoding.DecodeString(ciphertextValue)
	if err != nil {
		return "", ErrSecretUnavailable
	}
	block, err := aes.NewCipher(vault.key)
	if err != nil {
		return "", ErrSecretUnavailable
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(nonce) != gcm.NonceSize() {
		return "", ErrSecretUnavailable
	}
	plaintext, err := gcm.Open(nil, nonce, ciphertext, additionalData)
	if err != nil && isV2 {
		// Existing v2 ciphertexts bound only the reference. Keep them readable while
		// all new writes bind both the reference and endpoint host.
		plaintext, err = gcm.Open(nil, nonce, ciphertext, []byte(strings.TrimSpace(reference)))
	}
	if err != nil || strings.TrimSpace(string(plaintext)) == "" {
		return "", ErrSecretUnavailable
	}
	return string(plaintext), nil
}

func ValidEnvironmentSecretReference(reference string) bool {
	reference = strings.TrimSpace(reference)
	return reference == "" || metadataSecretReference.MatchString(reference)
}

func (EnvironmentSecretResolver) Resolve(_ context.Context, reference string) (string, error) {
	reference = strings.TrimSpace(reference)
	if reference == "" || !ValidEnvironmentSecretReference(reference) {
		return "", ErrSecretUnavailable
	}
	value, found := os.LookupEnv(reference)
	if !found || strings.TrimSpace(value) == "" {
		return "", ErrSecretUnavailable
	}
	return strings.TrimSpace(value), nil
}
