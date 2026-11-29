package demo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	SchemaVersion          = "velvet-demo-corpus-v1"
	maxManifestBytes       = 1 << 20
	maxAssets              = 64
	maxAssetBytes    int64 = 8 << 30
)

var (
	idPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,79}$`)
	digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type Manifest struct {
	SchemaVersion string  `json:"schemaVersion"`
	CorpusID      string  `json:"corpusId"`
	LibraryName   string  `json:"libraryName"`
	Assets        []Asset `json:"assets"`
}

type Asset struct {
	ID                     string       `json:"id"`
	RelativePath           string       `json:"relativePath"`
	SHA256                 string       `json:"sha256"`
	Bytes                  int64        `json:"bytes"`
	MediaType              string       `json:"mediaType"`
	Source                 string       `json:"source"`
	Attribution            string       `json:"attribution"`
	SPDXLicense            string       `json:"spdxLicense"`
	RedistributionApproved bool         `json:"redistributionApproved"`
	Generator              Generator    `json:"generator"`
	Presentation           Presentation `json:"presentation"`
	Captions               []Caption    `json:"captions"`
}

type Generator struct {
	Tool    string `json:"tool"`
	Version string `json:"version"`
	Recipe  string `json:"recipe"`
}

type Presentation struct {
	Kind         string `json:"kind"`
	Projection   string `json:"projection"`
	StereoLayout string `json:"stereoLayout"`
}

type Caption struct {
	Language string `json:"language"`
	Format   string `json:"format"`
	Embedded bool   `json:"embedded"`
}

type VerifiedCorpus struct {
	CorpusID   string
	AssetCount int
	TotalBytes int64
}

func LoadManifest(path string) (Manifest, error) {
	file, err := os.Open(path)
	if err != nil {
		return Manifest{}, fmt.Errorf("open demo corpus manifest: %w", err)
	}
	defer file.Close()
	decoder := json.NewDecoder(io.LimitReader(file, maxManifestBytes+1))
	decoder.DisallowUnknownFields()
	var manifest Manifest
	if err := decoder.Decode(&manifest); err != nil {
		return Manifest{}, fmt.Errorf("decode demo corpus manifest: %w", err)
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return Manifest{}, err
	}
	if err := manifest.Validate(); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); errors.Is(err, io.EOF) {
		return nil
	} else if err != nil {
		return fmt.Errorf("decode demo corpus manifest trailer: %w", err)
	}
	return errors.New("demo corpus manifest contains multiple JSON values")
}

func (manifest Manifest) Validate() error {
	if manifest.SchemaVersion != SchemaVersion {
		return fmt.Errorf("demo corpus schemaVersion must be %q", SchemaVersion)
	}
	if !idPattern.MatchString(manifest.CorpusID) {
		return errors.New("demo corpusId is invalid")
	}
	if !boundedText(manifest.LibraryName, 1, 160) {
		return errors.New("demo libraryName is invalid")
	}
	if len(manifest.Assets) < 2 || len(manifest.Assets) > maxAssets {
		return fmt.Errorf("demo corpus must contain between 2 and %d assets", maxAssets)
	}
	ids, paths := make(map[string]struct{}, len(manifest.Assets)), make(map[string]struct{}, len(manifest.Assets))
	hasFlat, hasVR, hasCaptions := false, false, false
	for index, asset := range manifest.Assets {
		if err := validateAsset(asset); err != nil {
			return fmt.Errorf("validate demo asset %d: %w", index, err)
		}
		if _, exists := ids[asset.ID]; exists {
			return fmt.Errorf("demo asset id %q is duplicated", asset.ID)
		}
		if _, exists := paths[asset.RelativePath]; exists {
			return fmt.Errorf("demo asset path %q is duplicated", asset.RelativePath)
		}
		ids[asset.ID], paths[asset.RelativePath] = struct{}{}, struct{}{}
		hasFlat = hasFlat || asset.Presentation.Kind == "flat"
		hasVR = hasVR || strings.HasPrefix(asset.Presentation.Kind, "vr")
		hasCaptions = hasCaptions || len(asset.Captions) > 0
	}
	if !hasFlat || !hasVR || !hasCaptions {
		return errors.New("demo corpus must include flat media, VR media, and captions")
	}
	return nil
}

func validateAsset(asset Asset) error {
	if !idPattern.MatchString(asset.ID) {
		return errors.New("id is invalid")
	}
	if !safeRelativePath(asset.RelativePath) {
		return errors.New("relativePath must be a safe relative media path")
	}
	if !digestPattern.MatchString(asset.SHA256) {
		return errors.New("sha256 must be a lowercase SHA-256 digest")
	}
	if asset.Bytes < 1 || asset.Bytes > maxAssetBytes {
		return fmt.Errorf("bytes must be between 1 and %d", maxAssetBytes)
	}
	if asset.MediaType != "video/mp4" {
		return errors.New("mediaType must be video/mp4")
	}
	if !validProvenance(asset.Source) || !boundedText(asset.Attribution, 1, 500) {
		return errors.New("source and attribution are required")
	}
	if !approvedLicense(asset.SPDXLicense) || !asset.RedistributionApproved {
		return errors.New("license is not approved for demo redistribution")
	}
	if !boundedText(asset.Generator.Tool, 1, 80) || !boundedText(asset.Generator.Version, 1, 80) ||
		!boundedText(asset.Generator.Recipe, 1, 4096) {
		return errors.New("generator provenance is incomplete")
	}
	if err := validatePresentation(asset.Presentation); err != nil {
		return err
	}
	if len(asset.Captions) > 1 {
		return errors.New("demo catalog supports at most one declared caption track per asset")
	}
	for _, caption := range asset.Captions {
		if !regexp.MustCompile(`^[a-z]{2,3}(-[A-Z]{2})?$`).MatchString(caption.Language) ||
			!oneOf(caption.Format, "mov_text", "webvtt") || !caption.Embedded {
			return errors.New("caption evidence is invalid or not embedded")
		}
	}
	return nil
}

func validatePresentation(presentation Presentation) error {
	switch presentation.Kind {
	case "flat":
		if presentation.Projection != "rectilinear" || presentation.StereoLayout != "mono" {
			return errors.New("flat presentation must be rectilinear mono")
		}
	case "vr180":
		if presentation.Projection != "equirectangular_180" ||
			!oneOf(presentation.StereoLayout, "side_by_side", "top_bottom") {
			return errors.New("VR180 presentation must declare equirectangular stereo geometry")
		}
	default:
		return errors.New("presentation kind must be flat or vr180")
	}
	return nil
}

func VerifyCorpus(ctx context.Context, manifest Manifest, root string) (VerifiedCorpus, error) {
	if err := manifest.Validate(); err != nil {
		return VerifiedCorpus{}, err
	}
	root = filepath.Clean(root)
	if !filepath.IsAbs(root) {
		return VerifiedCorpus{}, errors.New("demo corpus root must be absolute")
	}
	result := VerifiedCorpus{CorpusID: manifest.CorpusID, AssetCount: len(manifest.Assets)}
	for _, asset := range manifest.Assets {
		if err := ctx.Err(); err != nil {
			return VerifiedCorpus{}, err
		}
		path := filepath.Join(root, filepath.FromSlash(asset.RelativePath))
		if !withinRoot(root, path) {
			return VerifiedCorpus{}, fmt.Errorf("demo asset %q escapes the corpus root", asset.ID)
		}
		info, err := os.Lstat(path)
		if err != nil {
			return VerifiedCorpus{}, fmt.Errorf("inspect demo asset %q: %w", asset.ID, err)
		}
		if !info.Mode().IsRegular() {
			return VerifiedCorpus{}, fmt.Errorf("demo asset %q must be a regular file", asset.ID)
		}
		if info.Size() != asset.Bytes {
			return VerifiedCorpus{}, fmt.Errorf("demo asset %q size does not match manifest", asset.ID)
		}
		digest, err := hashFile(ctx, path, asset.Bytes)
		if err != nil {
			return VerifiedCorpus{}, fmt.Errorf("hash demo asset %q: %w", asset.ID, err)
		}
		if digest != asset.SHA256 {
			return VerifiedCorpus{}, fmt.Errorf("demo asset %q checksum does not match manifest", asset.ID)
		}
		result.TotalBytes += asset.Bytes
	}
	return result, nil
}

func hashFile(ctx context.Context, path string, expectedBytes int64) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	buffer := make([]byte, 128<<10)
	limited := io.LimitReader(file, expectedBytes+1)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		read, readErr := limited.Read(buffer)
		if read > 0 {
			_, _ = hash.Write(buffer[:read])
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return "", readErr
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func safeRelativePath(value string) bool {
	if value == "" || filepath.IsAbs(value) || strings.Contains(value, `\`) {
		return false
	}
	clean := filepath.Clean(filepath.FromSlash(value))
	return clean != "." && clean != ".." && !strings.HasPrefix(clean, ".."+string(filepath.Separator)) &&
		filepath.ToSlash(clean) == value
}

func withinRoot(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func validProvenance(value string) bool {
	if !boundedText(value, 1, 500) {
		return false
	}
	parsed, err := url.Parse(value)
	return err == nil && parsed.User == nil && (parsed.Scheme == "urn" || parsed.Scheme == "https")
}

func approvedLicense(value string) bool {
	return oneOf(value, "CC0-1.0", "CC-BY-3.0", "CC-BY-4.0", "CC-BY-SA-4.0", "PDM-1.0")
}

func boundedText(value string, minimum, maximum int) bool {
	trimmed := strings.TrimSpace(value)
	return len(trimmed) >= minimum && len(trimmed) <= maximum
}

func oneOf(value string, options ...string) bool {
	for _, option := range options {
		if value == option {
			return true
		}
	}
	return false
}
