package stashparity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
)

// StashLatestReleaseURL is GitHub's latest published (not draft, not
// prerelease) Stash release.
const StashLatestReleaseURL = "https://api.github.com/repos/stashapp/stash/releases/latest"

var stashReleaseTag = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

// LatestStashRelease reads the tag of the latest published Stash release. It
// refuses drafts, prereleases and tags that are not vMAJOR.MINOR.PATCH.
func LatestStashRelease(ctx context.Context, client *http.Client, url string) (string, error) {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	response, err := client.Do(request)
	if err != nil {
		return "", fmt.Errorf("read latest Stash release: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("read latest Stash release: %s", response.Status)
	}
	var release struct {
		TagName    string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<22)).Decode(&release); err != nil {
		return "", fmt.Errorf("decode latest Stash release: %w", err)
	}
	if release.Draft || release.Prerelease || !stashReleaseTag.MatchString(release.TagName) {
		return "", fmt.Errorf("latest Stash release %q is not a published vMAJOR.MINOR.PATCH release", release.TagName)
	}
	return release.TagName, nil
}

// ResolveStashImage pins a Stash release tag to digests by reading its image
// index from the registry. It pulls nothing.
func ResolveStashImage(ctx context.Context, release string) (StashImageRef, error) {
	if !stashReleaseTag.MatchString(release) {
		return StashImageRef{}, fmt.Errorf("Stash release %q is not vMAJOR.MINOR.PATCH", release)
	}
	raw, err := docker(ctx, "buildx", "imagetools", "inspect", "--raw", StashImage+":"+release)
	if err != nil {
		return StashImageRef{}, fmt.Errorf("resolve Stash %s image: %w", release, err)
	}
	return ParseStashImageIndex(release, []byte(raw))
}

// ParseStashImageIndex reads the raw OCI image index of a Stash release. The
// index digest is the SHA-256 of exactly these bytes. Every platform the
// goldens are produced on must be present.
func ParseStashImageIndex(release string, raw []byte) (StashImageRef, error) {
	var index struct {
		Manifests []struct {
			Digest   string `json:"digest"`
			Platform struct {
				OS           string `json:"os"`
				Architecture string `json:"architecture"`
			} `json:"platform"`
		} `json:"manifests"`
	}
	if err := json.Unmarshal(raw, &index); err != nil {
		return StashImageRef{}, fmt.Errorf("decode Stash %s image index: %w", release, err)
	}
	sum := sha256.Sum256(raw)
	image := StashImageRef{Release: release, ImageIndex: StashImage + "@sha256:" + hex.EncodeToString(sum[:]),
		PlatformDigests: map[string]string{}}
	for _, manifest := range index.Manifests {
		platform := manifest.Platform.OS + "/" + manifest.Platform.Architecture
		if _, wanted := StashPlatformDigests[platform]; wanted {
			image.PlatformDigests[platform] = manifest.Digest
		}
	}
	var missing []string
	for platform := range StashPlatformDigests {
		if image.PlatformDigests[platform] == "" {
			missing = append(missing, platform)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return StashImageRef{}, fmt.Errorf("Stash %s image has no %s manifest", release, strings.Join(missing, ", "))
	}
	return image, nil
}
