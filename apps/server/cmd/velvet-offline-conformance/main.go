package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/postgresconn"
)

const (
	conformanceLibraryName = "Offline Release Conformance"
	previousLibraryID      = "00000000-0000-4000-8000-000000000001"
	// Assets in demo/corpus/manifest.json.
	demoSceneCount = 3
)

type playbackPlanRequest struct {
	Capabilities map[string]any `json:"capabilities"`
}

func newPlaybackPlanRequest(capabilities map[string]any) playbackPlanRequest {
	return playbackPlanRequest{Capabilities: capabilities}
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(arguments []string) error {
	if len(arguments) == 0 {
		return errors.New("usage: velvet-offline-conformance issuer|supervise|backup-marker|remove-source-for-restore-proof|workflow|demo|mutate|verify")
	}
	switch arguments[0] {
	case "issuer":
		return runIssuer(arguments[1:])
	case "supervise":
		return runSupervisor(arguments[1:])
	case "backup-marker":
		return runBackupMarker(arguments[1:])
	case "remove-source-for-restore-proof":
		return runRemoveSourceForRestoreProof(arguments[1:])
	case "workflow", "demo", "mutate", "verify":
		return runClient(arguments[0], arguments[1:])
	default:
		return fmt.Errorf("unknown conformance command %q", arguments[0])
	}
}

func runRemoveSourceForRestoreProof(arguments []string) error {
	flags := flag.NewFlagSet("remove-source-for-restore-proof", flag.ContinueOnError)
	libraryID := flags.String("library-id", "", "library whose source will be recovered")
	sourceID := flags.String("source-id", "", "source to remove before restore")
	assetID := flags.String("asset-id", "", "generated asset to regenerate after restore")
	playbackSessionID := flags.String("playback-session-id", "", "opaque playback session to discard")
	databaseDSN := flags.String("database-dsn", os.Getenv("VELVET_DATABASE_DSN"),
		"the server's PostgreSQL database (default $VELVET_DATABASE_DSN)")
	if err := flags.Parse(arguments); err != nil {
		return err
	}
	if strings.TrimSpace(*databaseDSN) == "" {
		return errors.New("remove-source-for-restore-proof requires the server's PostgreSQL database DSN")
	}
	if flags.NArg() != 0 || !validOpaqueID(*libraryID) || !validOpaqueID(*sourceID) ||
		!validOpaqueID(*assetID) || !validOpaqueID(*playbackSessionID) {
		return errors.New("remove-source-for-restore-proof requires valid opaque library, source, asset, and playback-session identities")
	}
	if err := removeRecoverableStateForRestoreProof(*databaseDSN, *libraryID, *sourceID, *assetID, *playbackSessionID); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]bool{"removed": true})
}

func removeRecoverableStateForRestoreProof(databaseDSN, libraryID, sourceID, assetID, playbackSessionID string) error {
	database, err := postgresconn.Open(databaseDSN)
	if err != nil {
		return errors.New("open restore-proof database")
	}
	defer database.Close()
	database.SetMaxOpenConns(1)
	transaction, err := database.Begin()
	if err != nil {
		return fmt.Errorf("begin restore-proof mutation: %w", err)
	}
	defer transaction.Rollback()
	for _, item := range []struct {
		query string
		args  []any
		name  string
	}{
		{`DELETE FROM playback_sessions WHERE id=$1`, []any{playbackSessionID}, "playback session"},
		{`DELETE FROM generated_assets WHERE id=$1`, []any{assetID}, "generated asset"},
		{`DELETE FROM library_source_memberships WHERE source_id=$1 AND library_id=$2`, []any{sourceID, libraryID}, "source membership"},
	} {
		result, executeErr := transaction.Exec(item.query, item.args...)
		if executeErr != nil {
			return fmt.Errorf("remove restore-proof %s: %w", item.name, executeErr)
		}
		removed, countErr := result.RowsAffected()
		if countErr != nil || removed != 1 {
			return fmt.Errorf("restore-proof %s was not removed exactly once", item.name)
		}
	}
	// Restore marks every ready asset stale for regeneration, so none may stay ready here.
	if _, err = transaction.Exec(`DELETE FROM generated_assets WHERE library_id=$1 AND status='ready'`, libraryID); err != nil {
		return fmt.Errorf("remove restore-proof ready assets: %w", err)
	}
	if err = transaction.Commit(); err != nil {
		return fmt.Errorf("commit restore-proof mutation: %w", err)
	}
	return nil
}

func removeSourceForRestoreProof(databaseDSN, libraryID, sourceID string) error {
	database, err := postgresconn.Open(databaseDSN)
	if err != nil {
		return errors.New("open restore-proof database")
	}
	defer database.Close()
	database.SetMaxOpenConns(1)
	result, err := database.Exec(`DELETE FROM library_source_memberships WHERE source_id=$1 AND library_id=$2`, sourceID, libraryID)
	if err != nil {
		return fmt.Errorf("remove restore-proof source: %w", err)
	}
	removed, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect restore-proof mutation: %w", err)
	}
	if removed != 1 {
		return errors.New("restore-proof source was not removed exactly once")
	}
	return nil
}

func runBackupMarker(arguments []string) error {
	if len(arguments) != 1 || !validBackupArtifactName(arguments[0]) {
		return errors.New("backup-marker requires one opaque backup artifact name")
	}
	marker, err := readBackupMarker("/data/backups", arguments[0])
	if err != nil {
		return err
	}
	_, err = fmt.Fprint(os.Stdout, marker)
	return err
}

func readBackupMarker(root, name string) (string, error) {
	file, err := os.Open(filepath.Join(root, name))
	if err != nil {
		return "", fmt.Errorf("open encrypted backup marker: %w", err)
	}
	defer file.Close()
	marker := make([]byte, 4)
	if _, err := io.ReadFull(file, marker); err != nil {
		return "", fmt.Errorf("read encrypted backup marker: %w", err)
	}
	return string(marker), nil
}

func validBackupArtifactName(name string) bool {
	const suffix = ".velvet-backup"
	id := strings.TrimSuffix(name, suffix)
	return id != name && validOpaqueID(id)
}

func validOpaqueID(id string) bool {
	if len(id) != 36 {
		return false
	}
	for index, character := range id {
		if index == 8 || index == 13 || index == 18 || index == 23 {
			if character != '-' {
				return false
			}
			continue
		}
		if !((character >= '0' && character <= '9') || (character >= 'a' && character <= 'f')) {
			return false
		}
	}
	return true
}

func runSupervisor(arguments []string) error {
	flags := flag.NewFlagSet("supervise", flag.ContinueOnError)
	gate := flags.String("gate", "", "file whose presence releases the server")
	if err := flags.Parse(arguments); err != nil {
		return err
	}
	command := flags.Args()
	if *gate == "" || len(command) == 0 {
		return errors.New("supervise requires --gate and a command")
	}
	for {
		if _, err := os.Stat(*gate); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("inspect conformance gate: %w", err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	executable, err := exec.LookPath(command[0])
	if err != nil {
		return fmt.Errorf("find supervised command: %w", err)
	}
	return syscall.Exec(executable, command, os.Environ())
}

func runIssuer(arguments []string) error {
	flags := flag.NewFlagSet("issuer", flag.ContinueOnError)
	listen := flags.String("listen", ":8443", "TLS listen address")
	issuer := flags.String("issuer", "https://oidc:8443", "issuer URL")
	certificate := flags.String("cert", "", "TLS certificate")
	keyPath := flags.String("key", "", "TLS private key")
	readyFile := flags.String("ready-file", "", "file created after the listener is bound")
	if err := flags.Parse(arguments); err != nil {
		return err
	}
	if *certificate == "" || *keyPath == "" {
		return errors.New("issuer requires --cert and --key")
	}
	signingKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return fmt.Errorf("generate issuer key: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(response http.ResponseWriter, _ *http.Request) {
		writeJSON(response, map[string]any{"issuer": *issuer, "jwks_uri": *issuer + "/jwks"})
	})
	mux.HandleFunc("GET /jwks", func(response http.ResponseWriter, _ *http.Request) {
		writeJSON(response, map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "kid": "offline-release", "use": "sig", "alg": "RS256",
			"n": base64.RawURLEncoding.EncodeToString(signingKey.N.Bytes()), "e": "AQAB",
		}}})
	})
	mux.HandleFunc("POST /token", func(response http.ResponseWriter, _ *http.Request) {
		token, tokenErr := signToken(signingKey, *issuer)
		if tokenErr != nil {
			http.Error(response, "token unavailable", http.StatusInternalServerError)
			return
		}
		writeJSON(response, map[string]any{"access_token": token, "token_type": "Bearer", "expires_in": 600})
	})
	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		return fmt.Errorf("listen for OIDC conformance issuer: %w", err)
	}
	defer listener.Close()
	if *readyFile != "" {
		if err := os.WriteFile(*readyFile, []byte("ready\n"), 0o600); err != nil {
			return fmt.Errorf("publish OIDC readiness: %w", err)
		}
	}
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	return server.ServeTLS(listener, *certificate, *keyPath)
}

// Core accepts only typed access tokens with a scope.
func signToken(key *rsa.PrivateKey, issuer string) (string, error) {
	header, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "at+jwt", "kid": "offline-release"})
	now := time.Now().UTC()
	claims, _ := json.Marshal(map[string]any{
		"iss": issuer, "sub": "offline-release-admin", "aud": "velvet-offline-conformance",
		"iat": now.Unix(), "exp": now.Add(10 * time.Minute).Unix(), "roles": []string{"admin"}, "scope": "openid",
	})
	unsigned := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(unsigned))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

type clientConfig struct {
	server, issuer, ca, libraryID, sourceID string
	sensitiveValues                         stringListFlag
}

type conformanceClient struct {
	server    string
	token     string
	http      *http.Client
	sensitive []string
}

type stringListFlag []string

func (values *stringListFlag) String() string { return strings.Join(*values, ",") }
func (values *stringListFlag) Set(value string) error {
	value = strings.TrimSpace(value)
	if value == "" || len(*values) >= 32 {
		return errors.New("sensitive conformance values must be non-empty and bounded")
	}
	*values = append(*values, value)
	return nil
}

func runClient(command string, arguments []string) error {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	config := clientConfig{}
	flags.StringVar(&config.server, "server", "http://velvet-server:8080", "Velvet Server URL")
	flags.StringVar(&config.issuer, "issuer", "https://oidc:8443", "OIDC issuer URL")
	flags.StringVar(&config.ca, "ca", "", "OIDC CA certificate")
	flags.StringVar(&config.libraryID, "library-id", "", "existing library ID")
	flags.StringVar(&config.sourceID, "source-id", "", "existing source ID")
	flags.Var(&config.sensitiveValues, "sensitive", "additional value diagnostics must not disclose")
	if err := flags.Parse(arguments); err != nil {
		return err
	}
	httpClient, err := trustedClient(config.ca)
	if err != nil {
		return err
	}
	token, err := fetchToken(httpClient, config.issuer)
	if err != nil {
		return err
	}
	client := conformanceClient{server: strings.TrimRight(config.server, "/"), token: token, http: httpClient,
		sensitive: append([]string(nil), config.sensitiveValues...)}
	switch command {
	case "workflow":
		return client.workflow()
	case "demo":
		return client.demoWorkflow()
	case "mutate":
		if config.libraryID == "" {
			return errors.New("mutate requires --library-id")
		}
		if err := client.waitReady(); err != nil {
			return err
		}
		return client.request(http.MethodPatch, "/api/v1/libraries/"+config.libraryID,
			map[string]any{"name": "Mutated after backup"}, nil, http.StatusOK)
	case "verify":
		if !validOpaqueID(config.libraryID) || !validOpaqueID(config.sourceID) {
			return errors.New("verify requires valid --library-id and --source-id")
		}
		return client.verify(config.libraryID, config.sourceID)
	}
	return nil
}

func (client conformanceClient) demoWorkflow() error {
	if err := client.waitReady(); err != nil {
		return err
	}
	var info struct {
		Deployment struct {
			Mode       string `json:"mode"`
			InstanceID string `json:"instanceId"`
			CorpusID   string `json:"corpusId"`
		} `json:"deployment"`
		Authentication struct {
			OIDCConfigured        bool `json:"oidcConfigured"`
			DeviceTokenConfigured bool `json:"deviceTokenConfigured"`
		} `json:"authentication"`
	}
	if err := client.request(http.MethodGet, "/api/v1/system/info", nil, &info, http.StatusOK); err != nil {
		return err
	}
	if info.Deployment.Mode != "demo" || info.Deployment.InstanceID != "public-demo-conformance" ||
		info.Deployment.CorpusID != "velvet-synthetic-demo-v1" || !info.Authentication.OIDCConfigured ||
		info.Authentication.DeviceTokenConfigured {
		return fmt.Errorf("demo deployment identity or authentication boundary is incorrect")
	}
	var health struct {
		Components []struct{ Name, Status string } `json:"components"`
	}
	if err := client.request(http.MethodGet, "/api/v1/health", nil, &health, http.StatusOK); err != nil {
		return err
	}
	disabled := map[string]bool{"stash_adapter": false, "outbound_metadata": false}
	for _, component := range health.Components {
		if _, expected := disabled[component.Name]; expected && component.Status == "disabled" {
			disabled[component.Name] = true
		}
	}
	if !disabled["stash_adapter"] || !disabled["outbound_metadata"] {
		return errors.New("demo deployment enabled an optional outbound component")
	}
	var libraries struct {
		Items []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"items"`
	}
	if err := client.request(http.MethodGet, "/api/v1/libraries?limit=10", nil, &libraries, http.StatusOK); err != nil {
		return err
	}
	if len(libraries.Items) != 1 || libraries.Items[0].Name != "Velvet Public Demo" {
		return fmt.Errorf("demo library bootstrap is not deterministic")
	}
	libraryID := libraries.Items[0].ID
	var scenes struct {
		Items []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"items"`
		Total int64 `json:"total"`
	}
	if err := client.request(http.MethodGet, "/api/v1/libraries/"+libraryID+"/scenes?limit=10", nil,
		&scenes, http.StatusOK); err != nil {
		return err
	}
	if len(scenes.Items) != demoSceneCount || scenes.Total != demoSceneCount {
		return fmt.Errorf("demo browse returned %d scenes, want %d", len(scenes.Items), demoSceneCount)
	}
	flatSceneID, hasFlat, hasVR, hasCaption := "", false, false, false
	for _, scene := range scenes.Items {
		var graph struct {
			Editions []struct {
				Presentations []struct {
					Kind, Projection, StereoLayout string
					Renditions                     []struct {
						SubtitleCodec string `json:"subtitleCodec"`
					} `json:"renditions"`
				} `json:"presentations"`
			} `json:"editions"`
		}
		if err := client.request(http.MethodGet, "/api/v1/scenes/"+scene.ID, nil, &graph, http.StatusOK); err != nil {
			return err
		}
		sceneFlat, sceneCaption := false, false
		for _, edition := range graph.Editions {
			for _, presentation := range edition.Presentations {
				if presentation.Kind == "flat" && presentation.Projection == "rectilinear" &&
					presentation.StereoLayout == "mono" {
					sceneFlat = true
				}
				if presentation.Kind == "vr" && presentation.Projection == "equirectangular_180" &&
					presentation.StereoLayout == "side_by_side" {
					hasVR = true
				}
				for _, rendition := range presentation.Renditions {
					sceneCaption = sceneCaption || rendition.SubtitleCodec == "mov_text"
				}
			}
		}
		// Later proofs play the captioned flat scene.
		hasFlat, hasCaption = hasFlat || sceneFlat, hasCaption || sceneCaption
		if sceneFlat && sceneCaption {
			flatSceneID = scene.ID
		}
	}
	if !hasFlat || !hasVR || !hasCaption || flatSceneID == "" {
		return fmt.Errorf("demo metadata coverage is incomplete")
	}
	var search struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
		Counts map[string]int64 `json:"counts"`
	}
	if err := client.request(http.MethodGet, "/api/v1/libraries/"+libraryID+
		"/search?q=Captioned&kind=scene&limit=10", nil, &search, http.StatusOK); err != nil {
		return err
	}
	if len(search.Items) != 1 || search.Counts["scene"] != 1 || search.Items[0].ID != flatSceneID {
		return errors.New("demo search did not resolve the captioned scene")
	}
	capabilities := map[string]any{
		"containers": []string{"mp4", "mov,mp4,m4a,3gp,3g2,mj2"}, "videoCodecs": []string{"mpeg4"},
		"audioCodecs": []string{"aac"}, "subtitleFormats": []string{"webvtt"}, "hdrFormats": []string{"sdr"},
		"maxWidth": 1920, "maxHeight": 1080, "maxBitrate": 20000000,
		"projections": []string{"rectilinear"}, "stereoLayouts": []string{"mono"},
		"vrViewModes": []string{"viewport_2d"}, "preferredSourceIds": []string{},
		"allowRemux": true, "allowTranscode": true,
	}
	var plan struct {
		SessionID string `json:"sessionId"`
	}
	if err := client.request(http.MethodPost, "/api/v1/scenes/"+flatSceneID+"/playback-plans",
		newPlaybackPlanRequest(capabilities),
		&plan, http.StatusOK); err != nil {
		return err
	}
	if plan.SessionID == "" {
		return errors.New("demo playback omitted its opaque session identity")
	}
	if err := client.poll("/api/v1/playback-sessions/"+plan.SessionID, "ready", 90*time.Second); err != nil {
		return err
	}
	var master []byte
	if err := client.request(http.MethodGet, "/api/v1/playback-sessions/"+plan.SessionID+"/master.m3u8",
		nil, &master, http.StatusOK); err != nil || !bytes.Contains(master, []byte("#EXTM3U")) ||
		!bytes.Contains(master, []byte("TYPE=SUBTITLES")) {
		return fmt.Errorf("demo HLS/caption manifest is incomplete: %w", err)
	}
	masterResources, err := hlsResourcePaths(master)
	if err != nil || len(masterResources) != 2 {
		return fmt.Errorf("demo HLS master resources are incomplete: %w", err)
	}
	mediaDelivered, captionsDelivered := false, false
	for _, playlistPath := range masterResources {
		var playlist []byte
		if err := client.request(http.MethodGet, playlistPath, nil, &playlist, http.StatusOK); err != nil {
			return err
		}
		resources, err := hlsResourcePaths(playlist)
		if err != nil || len(resources) == 0 {
			return fmt.Errorf("demo HLS child playlist is incomplete: %w", err)
		}
		if bytes.Contains(playlist, []byte("#EXT-X-MAP")) {
			if len(resources) < 2 {
				return errors.New("demo media playlist omitted initialization or segment data")
			}
			for _, resourcePath := range resources {
				var content []byte
				if err := client.request(http.MethodGet, resourcePath, nil, &content, http.StatusOK); err != nil || len(content) == 0 {
					return fmt.Errorf("demo HLS media resource was not delivered: %w", err)
				}
			}
			mediaDelivered = true
			continue
		}
		var caption []byte
		if err := client.request(http.MethodGet, resources[0], nil, &caption, http.StatusOK); err != nil ||
			!bytes.HasPrefix(caption, []byte("WEBVTT")) {
			return fmt.Errorf("demo WebVTT caption resource was not delivered: %w", err)
		}
		captionsDelivered = true
	}
	if !mediaDelivered || !captionsDelivered {
		return errors.New("demo media and caption delivery coverage is incomplete")
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"status": "passed", "browse": true,
		"search": true, "playback": true, "captions": true, "flat": true, "vr180": true,
		"corpusId": info.Deployment.CorpusID})
}

func hlsResourcePaths(contents []byte) ([]string, error) {
	if len(contents) == 0 || len(contents) > 1<<20 {
		return nil, errors.New("HLS manifest size is invalid")
	}
	paths := make([]string, 0, 8)
	seen := map[string]struct{}{}
	for _, line := range strings.Split(string(contents), "\n") {
		line = strings.TrimSpace(line)
		candidates := []string{}
		if line != "" && !strings.HasPrefix(line, "#") {
			candidates = append(candidates, line)
		}
		if marker := strings.Index(line, `URI="`); marker >= 0 {
			value := line[marker+5:]
			if end := strings.IndexByte(value, '"'); end >= 0 {
				candidates = append(candidates, value[:end])
			} else {
				return nil, errors.New("HLS manifest contains an unterminated resource URI")
			}
		}
		for _, candidate := range candidates {
			if !strings.HasPrefix(candidate, "/api/v1/playback-sessions/") || strings.ContainsAny(candidate, "?#") {
				return nil, errors.New("HLS manifest contains a non-opaque resource URI")
			}
			if _, duplicate := seen[candidate]; !duplicate {
				seen[candidate] = struct{}{}
				paths = append(paths, candidate)
			}
			if len(paths) > 64 {
				return nil, errors.New("HLS manifest contains too many resources")
			}
		}
	}
	return paths, nil
}

func trustedClient(certificatePath string) (*http.Client, error) {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if certificatePath != "" {
		contents, readErr := os.ReadFile(certificatePath)
		if readErr != nil {
			return nil, fmt.Errorf("load conformance CA: %w", readErr)
		}
		if !pool.AppendCertsFromPEM(contents) {
			return nil, errors.New("load conformance CA: certificate is not valid PEM")
		}
	}
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
	}}, nil
}

func fetchToken(client *http.Client, issuer string) (string, error) {
	response, err := client.Post(strings.TrimRight(issuer, "/")+"/token", "application/json", bytes.NewReader([]byte("{}")))
	if err != nil {
		return "", fmt.Errorf("request conformance token: %w", err)
	}
	defer response.Body.Close()
	var payload struct {
		AccessToken string `json:"access_token"`
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&payload) != nil || payload.AccessToken == "" {
		return "", fmt.Errorf("conformance token returned status %d", response.StatusCode)
	}
	return payload.AccessToken, nil
}

func (client conformanceClient) workflow() error {
	if err := client.waitReady(); err != nil {
		return err
	}
	var health struct {
		Components []struct{ Name, Status string } `json:"components"`
	}
	if err := client.request(http.MethodGet, "/api/v1/health", nil, &health, http.StatusOK); err != nil {
		return err
	}
	disabledComponents := map[string]bool{"outbound_metadata": false, "stash_adapter": false}
	for _, component := range health.Components {
		if _, required := disabledComponents[component.Name]; required && component.Status != "disabled" {
			return fmt.Errorf("optional outbound component %s is %s", component.Name, component.Status)
		}
		if component.Status == "disabled" {
			if _, required := disabledComponents[component.Name]; required {
				disabledComponents[component.Name] = true
			}
		}
	}
	for name, observed := range disabledComponents {
		if !observed {
			return fmt.Errorf("health response omitted disabled component %s", name)
		}
	}
	var upgradedLibrary struct {
		Name string `json:"name"`
	}
	if err := client.request(http.MethodGet, "/api/v1/libraries/"+previousLibraryID, nil,
		&upgradedLibrary, http.StatusOK); err != nil {
		return fmt.Errorf("read previous-release library after upgrade: %w", err)
	}
	if upgradedLibrary.Name != "Main Library" {
		return fmt.Errorf("previous-release library changed during upgrade: %q", upgradedLibrary.Name)
	}
	var library struct {
		ID string `json:"id"`
	}
	if err := client.request(http.MethodPost, "/api/v1/libraries", map[string]any{"name": conformanceLibraryName},
		&library, http.StatusCreated); err != nil {
		return err
	}
	var source struct {
		ID string `json:"id"`
	}
	if err := client.request(http.MethodPost, "/api/v1/libraries/"+library.ID+"/sources", map[string]any{
		"name": "Offline media", "kind": "filesystem", "locator": "/media", "enabled": true,
	}, &source, http.StatusCreated); err != nil {
		return err
	}
	if source.ID == "" {
		return errors.New("library source creation omitted its identity")
	}
	var scan struct {
		ID string `json:"id"`
	}
	if err := client.request(http.MethodPost, "/api/v1/libraries/"+library.ID+"/scans", nil, &scan, http.StatusAccepted); err != nil {
		return err
	}
	if err := client.poll("/api/v1/libraries/"+library.ID+"/scans/"+scan.ID, "completed", 60*time.Second); err != nil {
		return err
	}
	files, blobID, err := client.waitFiles(library.ID)
	if err != nil {
		return err
	}
	if len(files) != 2 || files[0] != blobID || files[1] != blobID {
		return fmt.Errorf("local exact-byte identification did not converge replicas: %#v", files)
	}
	var scenes struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := client.waitJSON("/api/v1/libraries/"+library.ID+"/scenes?limit=10", func() bool {
		return len(scenes.Items) == 1 && scenes.Items[0].ID != ""
	}, &scenes, 60*time.Second); err != nil {
		return err
	}
	var generated struct {
		Asset struct {
			ID string `json:"id"`
		} `json:"asset"`
		Job struct {
			ID string `json:"id"`
		} `json:"job"`
	}
	if err := client.request(http.MethodPost, "/api/v1/libraries/"+library.ID+"/generated-assets/thumbnails",
		map[string]any{"blobId": blobID, "idempotencyKey": "offline-release-thumbnail", "width": 320, "height": 180, "timestampMs": 0},
		&generated, http.StatusAccepted, http.StatusOK); err != nil {
		return err
	}
	if generated.Asset.ID == "" || generated.Job.ID == "" {
		return errors.New("thumbnail request omitted its asset or job identity")
	}
	if err := client.poll("/api/v1/libraries/"+library.ID+"/generated-assets/"+generated.Asset.ID, "ready", 60*time.Second); err != nil {
		return err
	}
	var content []byte
	if err := client.request(http.MethodGet, "/api/v1/libraries/"+library.ID+"/generated-assets/"+generated.Asset.ID+"/content",
		nil, &content, http.StatusOK); err != nil || len(content) == 0 {
		return fmt.Errorf("generated asset was not deliverable: %w", err)
	}
	var plan struct {
		SessionID string `json:"sessionId"`
	}
	capabilities := map[string]any{
		"containers": []string{"mp4", "mov,mp4,m4a,3gp,3g2,mj2"}, "videoCodecs": []string{"mpeg4"},
		"audioCodecs": []string{"aac"}, "subtitleFormats": []string{"webvtt"}, "hdrFormats": []string{"sdr"},
		"maxWidth": 1920, "maxHeight": 1080, "maxBitrate": 20000000,
		"projections": []string{"rectilinear"}, "stereoLayouts": []string{"mono"},
		"vrViewModes": []string{"viewport_2d"}, "preferredSourceIds": []string{},
		"allowRemux": true, "allowTranscode": true,
	}
	if err := client.request(http.MethodPost, "/api/v1/scenes/"+scenes.Items[0].ID+"/playback-plans",
		newPlaybackPlanRequest(capabilities), &plan, http.StatusOK); err != nil {
		return err
	}
	if plan.SessionID == "" {
		return errors.New("playback plan omitted its opaque session identity")
	}
	if err := client.poll("/api/v1/playback-sessions/"+plan.SessionID, "ready", 90*time.Second); err != nil {
		return err
	}
	var manifest []byte
	if err := client.request(http.MethodGet, "/api/v1/playback-sessions/"+plan.SessionID+"/master.m3u8", nil,
		&manifest, http.StatusOK); err != nil || !bytes.Contains(manifest, []byte("#EXTM3U")) {
		return fmt.Errorf("opaque HLS manifest was not delivered: %w", err)
	}
	var audits struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := client.request(http.MethodGet, "/api/v1/audit/events?limit=100", nil, &audits, http.StatusOK); err != nil || len(audits.Items) == 0 {
		return fmt.Errorf("offline administrative actions were not audited: %w", err)
	}
	providerID, providerJobID, err := client.verifyDisabledProviderAudit(library.ID, scenes.Items[0].ID)
	if err != nil {
		return err
	}
	sensitive := append([]string{}, client.sensitive...)
	sensitive = append(sensitive, library.ID, source.ID, scan.ID, blobID, scenes.Items[0].ID,
		generated.Asset.ID, generated.Job.ID, plan.SessionID, providerID, providerJobID,
		"Offline denied provider", "https://forbidden.invalid/metadata")
	if err := client.assertDiagnosticsRedacted(sensitive...); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]string{
		"libraryId": library.ID, "sourceId": source.ID, "scanId": scan.ID,
		"sceneId": scenes.Items[0].ID, "blobId": blobID, "assetId": generated.Asset.ID,
		"assetJobId": generated.Job.ID, "playbackSessionId": plan.SessionID,
		"providerId": providerID, "providerJobId": providerJobID,
	})
}

func (client conformanceClient) verifyDisabledProviderAudit(libraryID, entityID string) (string, string, error) {
	var provider struct {
		ID              string `json:"id"`
		OutboundEnabled bool   `json:"outboundEnabled"`
	}
	request := map[string]any{
		"key": "offline-denied", "name": "Offline denied provider", "version": "1",
		"adapter": "custom_json", "contentProfile": "unspecified",
		"endpoint": "https://forbidden.invalid/metadata", "secretReference": "",
		"allowedFields": []string{"name"}, "imageHosts": []string{}, "timeoutMs": 100,
		"maxRetries": 0, "maxResultBytes": 1024, "requestBudget": 1,
		"autoGalleryPull": false, "refreshIntervalHours": 24,
	}
	if err := client.request(http.MethodPost, "/api/v1/libraries/"+libraryID+"/metadata/providers",
		request, &provider, http.StatusCreated); err != nil {
		return "", "", err
	}
	if provider.ID == "" || provider.OutboundEnabled {
		return "", "", errors.New("new metadata provider was not private by default")
	}
	var job struct {
		ID string `json:"id"`
	}
	if err := client.request(http.MethodPost, "/api/v1/libraries/"+libraryID+"/metadata/providers/"+provider.ID+"/runs",
		map[string]any{"entityId": entityID, "idempotencyKey": "offline-denied-provider-run"},
		&job, http.StatusAccepted, http.StatusOK); err != nil {
		return "", "", err
	}
	if job.ID == "" {
		return "", "", errors.New("disabled provider run omitted its durable job identity")
	}
	if err := client.poll("/api/v1/libraries/"+libraryID+"/jobs/"+job.ID, "failed", 30*time.Second); err != nil {
		return "", "", err
	}
	var events struct {
		Items []struct {
			Action string `json:"action"`
		} `json:"items"`
	}
	if err := client.request(http.MethodGet, "/api/v1/libraries/"+libraryID+"/metadata/providers/"+provider.ID+"/events",
		nil, &events, http.StatusOK); err != nil {
		return "", "", err
	}
	for _, event := range events.Items {
		if event.Action == "run_denied" {
			return provider.ID, job.ID, nil
		}
	}
	return "", "", errors.New("disabled provider run did not produce durable denial audit evidence")
}

func (client conformanceClient) assertDiagnosticsRedacted(sensitive ...string) error {
	for _, path := range []string{"/api/v1/system/info", "/api/v1/health"} {
		var payload []byte
		if err := client.request(http.MethodGet, path, nil, &payload, http.StatusOK); err != nil {
			return err
		}
		for _, value := range append(sensitive, conformanceLibraryName, "/media", "offline-release-admin") {
			if value != "" && bytes.Contains(payload, []byte(value)) {
				return fmt.Errorf("diagnostic %s disclosed a conformance sentinel", path)
			}
		}
	}
	return nil
}

func (client conformanceClient) waitReady() error {
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if err := client.request(http.MethodGet, "/readyz", nil, nil, http.StatusOK); err == nil {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return errors.New("Velvet Server did not become ready")
}

func (client conformanceClient) waitFiles(libraryID string) ([]string, string, error) {
	var payload struct {
		Items []struct {
			BlobID     string `json:"blobId"`
			Inspection struct {
				Status string `json:"status"`
			} `json:"inspection"`
		} `json:"items"`
	}
	err := client.waitJSON("/api/v1/libraries/"+libraryID+"/files?limit=10", func() bool {
		return len(payload.Items) == 2 && payload.Items[0].Inspection.Status == "completed" && payload.Items[1].Inspection.Status == "completed"
	}, &payload, 60*time.Second)
	if err != nil {
		return nil, "", err
	}
	return []string{payload.Items[0].BlobID, payload.Items[1].BlobID}, payload.Items[0].BlobID, nil
}

func (client conformanceClient) verify(libraryID, sourceID string) error {
	if err := client.waitReady(); err != nil {
		return err
	}
	var library struct {
		Name string `json:"name"`
	}
	if err := client.request(http.MethodGet, "/api/v1/libraries/"+libraryID, nil, &library, http.StatusOK); err != nil {
		return err
	}
	if library.Name != conformanceLibraryName {
		return fmt.Errorf("restore did not recover library metadata: %q", library.Name)
	}
	var source struct {
		ID string `json:"id"`
	}
	if err := client.request(http.MethodGet, "/api/v1/libraries/"+libraryID+"/sources/"+sourceID, nil, &source, http.StatusOK); err != nil {
		return fmt.Errorf("restore did not recover the removed source: %w", err)
	}
	if source.ID != sourceID {
		return errors.New("restore returned the wrong recovered source identity")
	}
	var scenes struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := client.request(http.MethodGet, "/api/v1/libraries/"+libraryID+"/scenes?limit=10", nil, &scenes, http.StatusOK); err != nil || len(scenes.Items) != 1 {
		return fmt.Errorf("restore did not recover canonical browse: %w", err)
	}
	if err := client.assertDiagnosticsRedacted(append(client.sensitive, libraryID)...); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"libraryId": libraryID, "restored": true})
}

func (client conformanceClient) poll(path, expected string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var payload struct {
			Status string `json:"status"`
		}
		if err := client.request(http.MethodGet, path, nil, &payload, http.StatusOK); err != nil {
			return err
		}
		if payload.Status == expected {
			return nil
		}
		if payload.Status == "failed" || payload.Status == "cancelled" || payload.Status == "revoked" {
			return fmt.Errorf("operation reached terminal status %s while waiting for %s", payload.Status, expected)
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for %s", path)
}

func (client conformanceClient) waitJSON(path string, ready func() bool, target any, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if err := client.request(http.MethodGet, path, nil, target, http.StatusOK); err != nil {
			return err
		}
		if ready() {
			status := ""
			if encoded, err := json.Marshal(target); err == nil {
				var state struct {
					Status string `json:"status"`
				}
				_ = json.Unmarshal(encoded, &state)
				status = state.Status
			}
			if status == "failed" || status == "cancelled" || status == "revoked" {
				return fmt.Errorf("operation reached terminal status %s", status)
			}
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for %s", path)
}

func (client conformanceClient) request(method, path string, input, output any, accepted ...int) error {
	var body io.Reader
	if input != nil {
		encoded, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(context.Background(), method, client.server+path, body)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+client.token)
	request.Header.Set("Velvet-API-Version", "v1")
	if input != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.http.Do(request)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return err
	}
	valid := false
	for _, status := range accepted {
		valid = valid || response.StatusCode == status
	}
	if !valid {
		return fmt.Errorf("%s %s returned %d: %s", method, path, response.StatusCode, strings.TrimSpace(string(payload)))
	}
	if output == nil {
		return nil
	}
	if bytesTarget, ok := output.(*[]byte); ok {
		*bytesTarget = append((*bytesTarget)[:0], payload...)
		return nil
	}
	if len(payload) == 0 {
		return errors.New("expected a JSON response")
	}
	return json.Unmarshal(payload, output)
}

func writeJSON(response http.ResponseWriter, value any) {
	response.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(response).Encode(value)
}
