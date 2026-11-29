package httpapi_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/offlineauthorization"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestOfflineDownloadAuthorizationBindsContentAccountPolicyAndPersistentKey(t *testing.T) {
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Offline fixture"})
	if err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(t.TempDir(), "key.pem")
	signer, err := offlineauthorization.Open(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	identity := &identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "download-owner", Roles: []string{"admin"}}}
	media := &playbackSessionStoreStub{original: storage.OriginalMediaLocation{
		LibraryID: library.ID, EditionID: "edition-a", PresentationID: "presentation-a", BlobID: "blob-a", SHA256: strings.Repeat("a", 64),
		SourceRoot: t.TempDir(), RelativePath: "neutral.mp4", SizeBytes: 10, Width: 1920, Height: 1080, Bitrate: 1000000,
	}}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{OfflineAuthorization: signer, Identity: identity, Audit: database, ClientPolicies: database, PlaybackSessions: media})
	response := performJSONRequest(t, handler.Routes(), http.MethodGet, "/api/v1/offline-authorization", nil, http.StatusOK)
	var trusted offlineauthorization.Context
	encoded, _ := json.Marshal(response)
	if err := json.Unmarshal(encoded, &trusted); err != nil {
		t.Fatal(err)
	}
	if trusted.Subject != httpapi.PrincipalIdentityDigest(identity.principal) || trusted.Environment != "production" || trusted.MaximumLifetimeSeconds != 2592000 {
		t.Fatalf("incorrect trusted account: %#v", trusted)
	}
	restart, err := offlineauthorization.Open(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if restart.Context(trusted.Subject, "production") != trusted {
		t.Fatal("server restart changed offline trust identity")
	}
	// Policy can permit a year of retention; the grant independently caps at 30 days.
	retention := int64(8760)
	items := int64(1)
	_, err = database.UpsertClientPolicyScope(ctx, "production", "installation", "default", storage.ClientPolicyPatch{DownloadRetentionHours: &retention, MaxDownloadItems: &items}, 0)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/scenes/scene-a/renditions/rendition-a/offline-authorization"
	before := time.Now().Unix()
	granted := performJSONRequest(t, handler.Routes(), http.MethodPost, path, nil, http.StatusOK)
	parts := strings.Split(granted["token"].(string), ".")
	if len(parts) != 3 {
		t.Fatal("grant is not compact JWS")
	}
	decode := func(s string) []byte {
		t.Helper()
		b, e := base64.RawURLEncoding.DecodeString(s)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	key, err := x509.ParsePKIXPublicKey(decode(trusted.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	signature := decode(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(signature) != 64 || !ecdsa.Verify(key.(*ecdsa.PublicKey), sum[:], new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])) {
		t.Fatal("server grant signature invalid")
	}
	var header map[string]string
	if err := json.Unmarshal(decode(parts[0]), &header); err != nil {
		t.Fatal(err)
	}
	if header["alg"] != "ES256" || header["typ"] != "velvet-offline+jwt" || header["kid"] != trusted.ServerID {
		t.Fatal("incorrect JWS protected header")
	}
	var claims offlineauthorization.Claims
	if err := json.Unmarshal(decode(parts[1]), &claims); err != nil {
		t.Fatal(err)
	}
	if claims.Issuer != trusted.ServerID || claims.Subject != trusted.Subject || claims.LibraryID != library.ID || claims.SceneID != "scene-a" || claims.EditionID != "edition-a" || claims.PresentationID != "presentation-a" || claims.RenditionID != "rendition-a" || claims.SHA256 != strings.Repeat("a", 64) || claims.SizeBytes != 10 || claims.IssuedAt < before || claims.ExpiresAt-claims.IssuedAt != 2592000 {
		t.Fatalf("incorrect content grant: %#v", claims)
	}
	if granted["downloadPath"] != "/api/v1/scenes/scene-a/renditions/rendition-a/original" {
		t.Fatal("incorrect authenticated download path")
	}
	media.original.SHA256 = strings.Repeat("c", 64)
	performJSONRequest(t, handler.Routes(), http.MethodPost, path, nil, http.StatusForbidden)
	media.original.SHA256 = strings.Repeat("a", 64)
	spatial := false
	_, err = database.UpsertClientPolicyScope(ctx, "production", "device_class", "unknown", storage.ClientPolicyPatch{SpatialSensingAllowed: &spatial}, 0)
	if err != nil {
		t.Fatal(err)
	}
	theaterOnly := performJSONRequest(t, handler.Routes(), http.MethodPost, path, nil, http.StatusOK)
	theaterParts := strings.Split(theaterOnly["token"].(string), ".")
	var theaterClaims offlineauthorization.Claims
	if err := json.Unmarshal(decode(theaterParts[1]), &theaterClaims); err != nil {
		t.Fatal(err)
	}
	if theaterClaims.Permissions.Immersive || theaterClaims.Permissions.Passthrough || theaterClaims.Permissions.MixedReality {
		t.Fatal("offline grant bypassed spatial-sensing denial")
	}
	denied := false
	_, err = database.UpsertClientPolicyScope(ctx, "production", "library", library.ID, storage.ClientPolicyPatch{OfflineStorageAllowed: &denied}, 0)
	if err != nil {
		t.Fatal(err)
	}
	performJSONRequest(t, handler.Routes(), http.MethodPost, path, nil, http.StatusForbidden)
	identity.principal.Roles = []string{"user"}
	performJSONRequest(t, handler.Routes(), http.MethodGet, "/api/v1/offline-authorization", nil, http.StatusForbidden)
	identity.err = httpapi.ErrUnauthenticated
	performJSONRequest(t, handler.Routes(), http.MethodPost, path, nil, http.StatusUnauthorized)
}
