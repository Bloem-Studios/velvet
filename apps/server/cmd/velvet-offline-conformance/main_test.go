package main

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/backup"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestSignTokenProducesVerifiableAdminOIDCToken(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	token, err := signToken(key, "https://oidc:8443")
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("unexpected token shape: %q", token)
	}
	headerJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || !strings.Contains(string(headerJSON), `"typ":"at+jwt"`) {
		t.Fatalf("token is not typed as an access token: %s (%v)", headerJSON, err)
	}
	unsigned := parts[0] + "." + parts[1]
	digest := sha256.Sum256([]byte(unsigned))
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatalf("decode signature: %v", err)
	}
	if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, digest[:], signature); err != nil {
		t.Fatalf("verify signature: %v", err)
	}
	claimsJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode claims: %v", err)
	}
	var claims struct {
		Issuer   string   `json:"iss"`
		Audience string   `json:"aud"`
		Roles    []string `json:"roles"`
		Scope    string   `json:"scope"`
	}
	if err := json.Unmarshal(claimsJSON, &claims); err != nil {
		t.Fatalf("parse claims: %v", err)
	}
	if claims.Issuer != "https://oidc:8443" || claims.Audience != "velvet-offline-conformance" ||
		len(claims.Roles) != 1 || claims.Roles[0] != "admin" || claims.Scope != "openid" {
		t.Fatalf("unexpected claims: %#v", claims)
	}
}

func TestTrustedClientRejectsInvalidCertificate(t *testing.T) {
	certificate := t.TempDir() + "/ca.pem"
	if err := os.WriteFile(certificate, []byte("not a certificate"), 0o600); err != nil {
		t.Fatalf("write certificate: %v", err)
	}
	if _, err := trustedClient(certificate); err == nil || !strings.Contains(err.Error(), "not valid PEM") {
		t.Fatalf("invalid certificate was not rejected safely: %v", err)
	}
}

func TestHLSResourcePathsAcceptOnlyBoundedOpaqueSessionResources(t *testing.T) {
	manifest := []byte("#EXTM3U\n#EXT-X-MAP:URI=\"/api/v1/playback-sessions/session/resources/init\"\n" +
		"/api/v1/playback-sessions/session/resources/segment\n")
	paths, err := hlsResourcePaths(manifest)
	if err != nil || len(paths) != 2 {
		t.Fatalf("parse opaque HLS resources: %#v %v", paths, err)
	}
	if _, err := hlsResourcePaths([]byte("#EXTM3U\nhttps://customer.invalid/media.m3u8\n")); err == nil {
		t.Fatal("external HLS resource was accepted")
	}
}

func TestPlaybackPlanRequestContainsOnlyCapabilities(t *testing.T) {
	payload, err := json.Marshal(newPlaybackPlanRequest(map[string]any{"containers": []string{"mp4"}}))
	if err != nil {
		t.Fatalf("marshal playback request: %v", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		t.Fatalf("decode playback request: %v", err)
	}
	if len(fields) != 1 || fields["capabilities"] == nil {
		t.Fatalf("playback request contains fields outside the public contract: %s", payload)
	}
}

func TestBackupMarkerReadsOnlyOpaqueArtifactsFromTheFixedRoot(t *testing.T) {
	root := t.TempDir()
	name := "0198f347-952a-7db6-a402-c6f412bb51f4.velvet-backup"
	if err := os.WriteFile(filepath.Join(root, name), []byte("VBE1encrypted"), 0o600); err != nil {
		t.Fatalf("write backup fixture: %v", err)
	}
	marker, err := readBackupMarker(root, name)
	if err != nil || marker != "VBE1" {
		t.Fatalf("read encrypted marker: %q %v", marker, err)
	}
	for _, invalid := range []string{"../customer.velvet-backup", "latest.velvet-backup", strings.ToUpper(name)} {
		if validBackupArtifactName(invalid) {
			t.Fatalf("unsafe backup artifact name was accepted: %q", invalid)
		}
	}
}

func TestRemoveSourceForRestoreProofDeletesOnlyTheSelectedSource(t *testing.T) {
	databasePath := storagetest.EmptyDSN(t)
	database, err := sql.Open("pgx", databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err = database.Exec(`CREATE TABLE library_source_memberships (library_id TEXT NOT NULL, source_id TEXT NOT NULL, PRIMARY KEY (library_id,source_id))`); err != nil {
		t.Fatal(err)
	}
	libraryID := "00000000-0000-4000-8000-000000000001"
	sourceID := "00000000-0000-4000-8000-000000000002"
	otherSourceID := "00000000-0000-4000-8000-000000000003"
	if _, err = database.Exec(`INSERT INTO library_source_memberships (source_id,library_id) VALUES ($1,$2),($3,$4)`, sourceID, libraryID, otherSourceID, libraryID); err != nil {
		t.Fatal(err)
	}
	if err = removeSourceForRestoreProof(databasePath, libraryID, sourceID); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err = database.QueryRow(`SELECT COUNT(*) FROM library_source_memberships WHERE library_id=$1`, libraryID).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 1 {
		t.Fatalf("expected one untouched source, got %d", remaining)
	}
	if err = removeSourceForRestoreProof(databasePath, libraryID, sourceID); err == nil {
		t.Fatal("expected repeated removal to fail closed")
	}
}

func TestRunRemoveSourceForRestoreProofRejectsInvalidIdentifiers(t *testing.T) {
	if err := runRemoveSourceForRestoreProof([]string{"--library-id", "../library", "--source-id", "00000000-0000-4000-8000-000000000002"}); err == nil {
		t.Fatal("expected invalid library identity to be rejected")
	}
}

func TestRemoveRecoverableStateForRestoreProofIsAtomicAndExact(t *testing.T) {
	databasePath := storagetest.EmptyDSN(t)
	database, err := sql.Open("pgx", databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	for _, statement := range []string{
		`CREATE TABLE library_source_memberships (library_id TEXT NOT NULL, source_id TEXT NOT NULL, PRIMARY KEY (library_id,source_id))`,
		`CREATE TABLE generated_assets (id TEXT PRIMARY KEY, library_id TEXT NOT NULL, status TEXT NOT NULL)`,
		`CREATE TABLE playback_sessions (id TEXT PRIMARY KEY)`,
	} {
		if _, err = database.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	libraryID := "00000000-0000-4000-8000-000000000001"
	sourceID := "00000000-0000-4000-8000-000000000002"
	assetID := "00000000-0000-4000-8000-000000000003"
	sessionID := "00000000-0000-4000-8000-000000000004"
	if _, err = database.Exec(`INSERT INTO library_source_memberships VALUES ($1,$2)`, libraryID, sourceID); err != nil {
		t.Fatal(err)
	}
	otherLibrary := "00000000-0000-4000-8000-000000000009"
	for _, asset := range [][3]string{
		{assetID, libraryID, "ready"},
		{"00000000-0000-4000-8000-000000000005", libraryID, "ready"},
		{"00000000-0000-4000-8000-000000000006", libraryID, "failed"},
		{"00000000-0000-4000-8000-000000000007", otherLibrary, "ready"},
	} {
		if _, err = database.Exec(`INSERT INTO generated_assets VALUES ($1,$2,$3)`, asset[0], asset[1], asset[2]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = database.Exec(`INSERT INTO playback_sessions VALUES ($1)`, sessionID); err != nil {
		t.Fatal(err)
	}
	if err = removeRecoverableStateForRestoreProof(databasePath, libraryID, sourceID, assetID, sessionID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"library_source_memberships", "playback_sessions"} {
		var count int
		if err = database.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("restore-proof table %s was not empty: %d %v", table, count, err)
		}
	}
	// Only the library's ready assets go; its failed one and other libraries' stay.
	var kept string
	if err = database.QueryRow(`SELECT string_agg(id, ',' ORDER BY id) FROM generated_assets`).Scan(&kept); err != nil ||
		kept != "00000000-0000-4000-8000-000000000006,00000000-0000-4000-8000-000000000007" {
		t.Fatalf("kept generated assets = %q, %v", kept, err)
	}
}

func TestRestoreProofRecoversRemovedSourceMembership(t *testing.T) {
	ctx := context.Background()
	databasePath := storagetest.DSN(t)
	database, err := storage.Open(ctx, storage.Config{DSN: databasePath})
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Restore proof"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{
		LibraryID: library.ID, Name: "Offline media", Kind: storage.LibrarySourceKindFilesystem,
		Locator: "/media", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	service, err := backup.New(database, backup.Config{Root: t.TempDir(), DatabaseDriver: "postgres", EncryptionKey: []byte("0123456789abcdef0123456789abcdef")})
	if err != nil {
		t.Fatal(err)
	}
	created, err := service.Create(ctx, library.ID, backup.CreateRequest{Encrypted: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = removeSourceForRestoreProof(databasePath, library.ID, source.ID); err != nil {
		t.Fatal(err)
	}
	plan, err := service.PlanRestore(ctx, library.ID, created.ID, backup.RestoreRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Conflicts) != 0 {
		t.Fatalf("source-membership loss produced conflicts: %#v", plan.Conflicts)
	}
	if _, err = service.ApplyRestore(ctx, library.ID, plan.RestoreID, plan.Confirmation); err != nil {
		t.Fatalf("apply restore proof: %v", err)
	}
	recovered, err := database.GetLibrarySource(ctx, source.ID)
	if err != nil || recovered.LibraryID != library.ID {
		t.Fatalf("source membership was not recovered: %#v %v", recovered, err)
	}
}

func TestDemoSceneCountMatchesTheCorpusManifest(t *testing.T) {
	contents, err := os.ReadFile("../../demo/corpus/manifest.json")
	if err != nil {
		t.Fatalf("read demo manifest: %v", err)
	}
	var manifest struct {
		Assets []json.RawMessage `json:"assets"`
	}
	if err := json.Unmarshal(contents, &manifest); err != nil {
		t.Fatalf("parse demo manifest: %v", err)
	}
	if len(manifest.Assets) != demoSceneCount {
		t.Fatalf("demo corpus has %d assets; the demo proof expects %d scenes", len(manifest.Assets), demoSceneCount)
	}
}
