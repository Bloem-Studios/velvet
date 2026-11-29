package offlineauthorization

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The SDK fixtures carry tokens this package signed, so the Swift and Kotlin
// verifiers are checked against the server's own encoding. Regenerate with
// VELVET_WRITE_OFFLINE_FIXTURES=1 (a new key each time; the private key is
// discarded).
const offlineDownloadFixture = "../../api/fixtures/offline-download.json"

const (
	fixtureInstallation      = "6f1c3a52-9d4e-4b7a-8c21-5e0f9a3b7d14"
	fixtureOtherInstallation = "6f1c3a52-9d4e-4b7a-8c21-5e0f9a3b7d15"
)

type downloadFixture struct {
	Context        Context           `json:"context"`
	Media          fixtureMedia      `json:"media"`
	Recipe         map[string]int64  `json:"recipe"`
	Token          string            `json:"token"`
	InstallationID string            `json:"installationId"`
	OfflineGrants  map[string]string `json:"offlineGrants"`
	GrantIDs       map[string]string `json:"offlineGrantIds"`
}

type fixtureMedia struct {
	EditionID      string `json:"editionId"`
	LibraryID      string `json:"libraryId"`
	PresentationID string `json:"presentationId"`
	RenditionID    string `json:"renditionId"`
	SceneID        string `json:"sceneId"`
	SHA256         string `json:"sha256"`
	SizeBytes      int64  `json:"sizeBytes"`
}

func TestOfflineDownloadFixtureTokensAreServerSigned(t *testing.T) {
	if os.Getenv("VELVET_WRITE_OFFLINE_FIXTURES") == "1" {
		writeOfflineDownloadFixture(t)
	}
	data, err := os.ReadFile(offlineDownloadFixture)
	if err != nil {
		t.Fatal(err)
	}
	var fixture downloadFixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	der, err := base64.RawURLEncoding.DecodeString(fixture.Context.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(der)
	if hex.EncodeToString(digest[:]) != fixture.Context.ServerID {
		t.Fatal("fixture server id is not the key fingerprint")
	}
	parsed, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		t.Fatal(err)
	}
	key := parsed.(*ecdsa.PublicKey)
	verify := func(token, typ string, claims any) {
		t.Helper()
		parts := strings.Split(token, ".")
		header, _ := base64.RawURLEncoding.DecodeString(parts[0])
		payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
		signature, _ := base64.RawURLEncoding.DecodeString(parts[2])
		sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		if len(signature) != 64 || !ecdsa.Verify(key, sum[:], new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])) {
			t.Fatal("fixture token signature invalid")
		}
		var fields map[string]string
		if err := json.Unmarshal(header, &fields); err != nil || fields["typ"] != typ || fields["kid"] != fixture.Context.ServerID || fields["alg"] != "ES256" {
			t.Fatalf("fixture header: %s", header)
		}
		decoder := json.NewDecoder(bytes.NewReader(payload))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(claims); err != nil {
			t.Fatal(err)
		}
	}
	var download Claims
	verify(fixture.Token, "velvet-offline+jwt", &download)
	if download.Subject != fixture.Context.Subject || download.RenditionID != fixture.Media.RenditionID || download.IssuedAt != 1000 || download.ExpiresAt != 4600 {
		t.Fatalf("download authorization claims: %#v", download)
	}
	expected := map[string]struct {
		installation, subject, rendition string
		iat, exp                         int64
	}{
		"valid":             {fixtureInstallation, fixture.Context.Subject, fixture.Media.RenditionID, 1000, 4000},
		"renewed":           {fixtureInstallation, fixture.Context.Subject, fixture.Media.RenditionID, 1500, 4400},
		"otherInstallation": {fixtureOtherInstallation, fixture.Context.Subject, fixture.Media.RenditionID, 1000, 4000},
		"otherAccount":      {fixtureInstallation, strings.Repeat("b", 64), fixture.Media.RenditionID, 1000, 4000},
		"otherMedia":        {fixtureInstallation, fixture.Context.Subject, "66666666-6666-4666-8666-666666666666", 1000, 4000},
	}
	if fixture.InstallationID != fixtureInstallation || len(fixture.OfflineGrants) != len(expected) {
		t.Fatalf("fixture grants: %v", fixture.OfflineGrants)
	}
	for name, want := range expected {
		var grant GrantClaims
		verify(fixture.OfflineGrants[name], GrantType, &grant)
		if grant.Installation != want.installation || grant.Subject != want.subject || grant.RenditionID != want.rendition ||
			grant.IssuedAt != want.iat || grant.ExpiresAt != want.exp || grant.ID != fixture.GrantIDs[name] || grant.SHA256 != fixture.Media.SHA256 {
			t.Fatalf("fixture grant %s: %#v", name, grant)
		}
	}
}

func writeOfflineDownloadFixture(t *testing.T) {
	t.Helper()
	var fixture downloadFixture
	data, err := os.ReadFile(offlineDownloadFixture)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	signer, err := Open(filepath.Join(t.TempDir(), "fixture.pem"))
	if err != nil {
		t.Fatal(err)
	}
	subject := strings.Repeat("a", 64)
	fixture.Context = signer.Context(subject, "production")
	media := fixture.Media
	fixture.Token, err = signer.Issue(Claims{Subject: subject, Environment: "production", LibraryID: media.LibraryID, SceneID: media.SceneID,
		EditionID: media.EditionID, PresentationID: media.PresentationID, RenditionID: media.RenditionID, SHA256: media.SHA256,
		SizeBytes: media.SizeBytes, PolicyRevision: 1}, time.Unix(1000, 0), 3600*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	fixture.InstallationID = fixtureInstallation
	fixture.OfflineGrants, fixture.GrantIDs = map[string]string{}, map[string]string{}
	grant := func(name, installation, account, rendition string, iat, exp int64, id string) {
		token, err := signer.IssueGrant(GrantClaims{ID: id, Subject: account, Installation: installation, Environment: "production",
			LibraryID: media.LibraryID, SceneID: media.SceneID, EditionID: media.EditionID, PresentationID: media.PresentationID,
			RenditionID: rendition, SHA256: media.SHA256, SizeBytes: media.SizeBytes, PolicyRevision: 1}, time.Unix(iat, 0), time.Unix(exp, 0))
		if err != nil {
			t.Fatal(err)
		}
		fixture.OfflineGrants[name], fixture.GrantIDs[name] = token, id
	}
	grant("valid", fixtureInstallation, subject, media.RenditionID, 1000, 4000, "a1a1a1a1-0000-4000-8000-000000000001")
	grant("renewed", fixtureInstallation, subject, media.RenditionID, 1500, 4400, "a1a1a1a1-0000-4000-8000-000000000002")
	grant("otherInstallation", fixtureOtherInstallation, subject, media.RenditionID, 1000, 4000, "a1a1a1a1-0000-4000-8000-000000000003")
	grant("otherAccount", fixtureInstallation, strings.Repeat("b", 64), media.RenditionID, 1000, 4000, "a1a1a1a1-0000-4000-8000-000000000004")
	grant("otherMedia", fixtureInstallation, subject, "66666666-6666-4666-8666-666666666666", 1000, 4000, "a1a1a1a1-0000-4000-8000-000000000005")
	encoded, err := json.MarshalIndent(fixture, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(offlineDownloadFixture, append(encoded, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}
