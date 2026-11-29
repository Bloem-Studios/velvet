// Package offlineauthorization issues bounded, content-bound grants for downloaded media.
// Grants are verified by SDKs against the key pinned during an authenticated connection.
package offlineauthorization

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const MaximumLifetime = 30 * 24 * time.Hour

// Context is fetched over the authenticated server connection and pinned with the
// local account scope. A token's own key must never be used as a trust anchor.
type Context struct {
	Version                string `json:"version"`
	ServerID               string `json:"serverId"`
	Subject                string `json:"subject"`
	Environment            string `json:"environment"`
	PublicKey              string `json:"publicKey"` // base64url DER SubjectPublicKeyInfo, P-256
	MaximumLifetimeSeconds int64  `json:"maximumLifetimeSeconds"`
}

type Permissions struct {
	Immersive    bool `json:"immersive"`
	Passthrough  bool `json:"passthrough"`
	MixedReality bool `json:"mixedReality"`
}

type Claims struct {
	Version        string      `json:"version"`
	Issuer         string      `json:"iss"`
	Subject        string      `json:"sub"`
	Environment    string      `json:"environment"`
	LibraryID      string      `json:"libraryId"`
	SceneID        string      `json:"sceneId"`
	EditionID      string      `json:"editionId"`
	PresentationID string      `json:"presentationId"`
	RenditionID    string      `json:"renditionId"`
	SHA256         string      `json:"sha256"`
	SizeBytes      int64       `json:"sizeBytes"`
	PolicyRevision int64       `json:"policyRevision"`
	Permissions    Permissions `json:"permissions"`
	IssuedAt       int64       `json:"iat"`
	ExpiresAt      int64       `json:"exp"`
}

type Signer struct {
	key           *ecdsa.PrivateKey
	publicKey, id string
}

// Open creates an app-private persistent key once. Atomic linking ensures another
// process can never load a partially written key. Replacing this key deliberately
// retires grants trusted under the former key after the client reconnects.
func Open(path string) (*Signer, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, fmt.Errorf("create offline authorization directory: %w", err)
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key, generationErr := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if generationErr != nil {
			return nil, generationErr
		}
		der, marshalErr := x509.MarshalPKCS8PrivateKey(key)
		if marshalErr != nil {
			return nil, marshalErr
		}
		temporary, createErr := os.CreateTemp(filepath.Dir(path), ".offline-key-*")
		if createErr != nil {
			return nil, createErr
		}
		defer os.Remove(temporary.Name())
		if _, err = temporary.Write(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})); err == nil {
			err = temporary.Sync()
		}
		closeErr := temporary.Close()
		if err != nil {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if err = os.Link(temporary.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, fmt.Errorf("read offline authorization key: %w", err)
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("offline authorization key must be a private regular file")
	}
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "PRIVATE KEY" || len(rest) != 0 {
		return nil, errors.New("invalid offline authorization key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("offline authorization requires P-256")
	}
	publicDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(publicDER)
	return &Signer{key: key, publicKey: base64.RawURLEncoding.EncodeToString(publicDER), id: hex.EncodeToString(digest[:])}, nil
}

func (s *Signer) Context(subject, environment string) Context {
	return Context{"v1", s.id, subject, environment, s.publicKey, int64(MaximumLifetime / time.Second)}
}

// Issue never accepts caller-controlled identity, clocks, or lifetimes at the HTTP
// boundary; its owner resolves them from catalog, principal, and effective policy.
func (s *Signer) Issue(claims Claims, now time.Time, lifetime time.Duration) (string, error) {
	if lifetime <= 0 || lifetime > MaximumLifetime || claims.SizeBytes <= 0 || claims.PolicyRevision < 0 ||
		len(claims.Subject) != 64 || (claims.Environment != "production" && claims.Environment != "demo") {
		return "", errors.New("invalid offline authorization")
	}
	digest, err := hex.DecodeString(claims.SHA256)
	if err != nil || len(digest) != 32 || hex.EncodeToString(digest) != claims.SHA256 {
		return "", errors.New("offline authorization requires canonical content digest")
	}
	for _, id := range []string{claims.LibraryID, claims.SceneID, claims.EditionID, claims.PresentationID, claims.RenditionID} {
		if len(id) == 0 || len(id) > 64 {
			return "", errors.New("invalid offline media identity")
		}
	}
	claims.Version, claims.Issuer = "v1", s.id
	claims.IssuedAt, claims.ExpiresAt = now.Unix(), now.Add(lifetime).Unix()
	return s.sign("velvet-offline+jwt", claims)
}

func (s *Signer) sign(typ string, claims any) (string, error) {
	header, _ := json.Marshal(map[string]string{"alg": "ES256", "typ": typ, "kid": s.id})
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	unsigned := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	sum := sha256.Sum256([]byte(unsigned))
	r, v, err := ecdsa.Sign(rand.Reader, s.key, sum[:])
	if err != nil {
		return "", err
	}
	signature := make([]byte, 64)
	r.FillBytes(signature[:32])
	v.FillBytes(signature[32:])
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}
