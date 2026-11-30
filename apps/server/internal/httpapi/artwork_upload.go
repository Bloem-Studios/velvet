package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/netguard"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const (
	maxArtworkUploadBytes     = 12 << 20
	maxArtworkUploadJSONBytes = 17 << 20
	// 32 megapixels is at most 128 MiB for one 4-byte decoded frame before
	// decoder/output overhead. Ordinary 4K artwork remains within this budget.
	maxArtworkDecodedPixels = 32_000_000
)

var (
	errArtworkRemoteInvalid = errors.New("invalid remote artwork URL")
	errArtworkRemoteFetch   = errors.New("remote artwork could not be fetched")
	errArtworkTooLarge      = errors.New("artwork decoded area exceeds the upload budget")
)

type artworkUploadRequest struct {
	Framing    *storage.ArtworkFraming `json:"framing,omitempty"`
	Filename   string                  `json:"filename,omitempty"`
	DataBase64 string                  `json:"dataBase64,omitempty"`
	URL        string                  `json:"url,omitempty"`
}

func (handler *Handler) uploadArtwork(response http.ResponseWriter, request *http.Request) {
	principal, ok := handler.requireArtwork(response, request, CommandManageCatalog)
	if !ok {
		return
	}
	if strings.TrimSpace(handler.generatedAssetRoot) == "" {
		writeAPIError(response, request, http.StatusServiceUnavailable, "artwork_upload_unavailable", "Artwork upload is unavailable.")
		return
	}
	libraryID := request.PathValue("libraryId")
	targetKind := storage.ArtworkTargetKind(request.PathValue("targetKind"))
	targetID, role := request.PathValue("targetId"), request.PathValue("role")
	if _, err := handler.artwork.GetArtwork(request.Context(), libraryID, targetKind, targetID, role); err != nil {
		handler.writeArtworkError(response, request, err)
		return
	}

	var body artworkUploadRequest
	request.Body = http.MaxBytesReader(response, request.Body, maxArtworkUploadJSONBytes)
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || len(body.Filename) > 255 {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_artwork_upload", "The artwork upload is not valid.")
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_artwork_upload", "The artwork upload is not valid.")
		return
	}
	remote := strings.TrimSpace(body.URL)
	encoded := strings.TrimSpace(body.DataBase64)
	if (remote == "") == (encoded == "") {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_artwork_upload", "Provide exactly one artwork file or URL.")
		return
	}

	if framing := body.Framing; framing != nil {
		if remote != "" || !validArtworkFraming(framing) {
			handler.writeArtworkError(response, request, storage.ErrArtworkInvalid)
			return
		}
		original, _, err := handler.jobs.GetGeneratedAsset(request.Context(), libraryID, framing.SourceAssetID)
		var identity struct {
			Framing *storage.ArtworkFraming `json:"framing"`
		}
		_ = json.Unmarshal(original.Parameters, &identity)
		if err != nil || original.Type != "thumbnail" || original.Status != "ready" || identity.Framing != nil {
			handler.writeArtworkError(response, request, storage.ErrArtworkInvalid)
			return
		}
	}
	var data []byte
	var err error
	if remote != "" {
		data, err = fetchRemoteArtwork(request.Context(), remote)
	} else {
		if comma := strings.Index(encoded, ","); strings.HasPrefix(encoded, "data:") && comma >= 0 {
			encoded = encoded[comma+1:]
		}
		data, err = base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(data) > maxArtworkUploadBytes {
			err = storage.ErrArtworkInvalid
		}
	}
	if err != nil {
		status, code, message := http.StatusBadRequest, "invalid_artwork_upload", "The artwork file or URL is not valid."
		if errors.Is(err, errArtworkRemoteFetch) {
			status, code, message = http.StatusBadGateway, "artwork_download_failed", "The remote artwork could not be downloaded."
		}
		writeAPIError(response, request, status, code, message)
		return
	}
	extension, err := validateArtworkImage(data)
	if err != nil {
		message := "The upload must be a valid JPEG, PNG, or GIF image."
		if errors.Is(err, errArtworkTooLarge) {
			message = "The artwork image dimensions are too large."
		}
		writeAPIError(response, request, http.StatusBadRequest, "invalid_artwork_upload", message)
		return
	}
	digestBytes := sha256.Sum256(data)
	digest := hex.EncodeToString(digestBytes[:])
	sourceRoot := filepath.Join(handler.generatedAssetRoot, "manual-artwork")
	relativePath := filepath.ToSlash(filepath.Join(libraryID, digest+extension))
	created, err := writeManagedArtworkFile(sourceRoot, relativePath, data)
	if err != nil {
		writeAPIError(response, request, http.StatusInternalServerError, "artwork_upload_failed", "The artwork could not be stored.")
		return
	}
	if created {
		defer func() {
			if err != nil {
				_ = os.Remove(filepath.Join(sourceRoot, filepath.FromSlash(relativePath)))
			}
		}()
	}
	blobID, err := handler.artwork.ImportManualArtwork(request.Context(), libraryID, sourceRoot,
		relativePath, digest, int64(len(data)), time.Now().UTC())
	if err != nil {
		handler.writeArtworkError(response, request, err)
		return
	}
	width, height := artworkUploadDimensions(targetKind, role)
	if body.Framing != nil {
		config, _, _ := image.DecodeConfig(bytes.NewReader(data))
		scale := math.Min(1, 2048/float64(max(config.Width, config.Height)))
		width, height = max(1, int64(float64(config.Width)*scale)), max(1, int64(float64(config.Height)*scale))
		// Include framing in job identity even for a crop of a solid-color image.
		framingJSON, _ := json.Marshal(body.Framing)
		framingDigest := sha256.Sum256(framingJSON)
		digest += "/" + hex.EncodeToString(framingDigest[:])
	}
	artwork, asset, job, queued, err := handler.jobs.StartUploadedArtwork(request.Context(), libraryID,
		jobservice.StartUploadedArtworkParams{TargetKind: targetKind, TargetID: targetID, Role: role,
			BlobID: blobID, Actor: principal.Subject, IdempotencyKey: "manual-artwork/" + string(targetKind) + "/" + targetID + "/" + role + "/" + digest,
			Width: width, Height: height, Framing: body.Framing})
	if err != nil {
		handler.writeArtworkError(response, request, err)
		return
	}
	status := http.StatusOK
	if queued {
		status = http.StatusAccepted
	}
	writeJSON(response, status, map[string]any{"artwork": toArtworkResponse(artwork),
		"asset": toGeneratedAssetResponse(asset, nil), "job": toJobResponse(job)})
}

func validArtworkFraming(f *storage.ArtworkFraming) bool {
	if strings.TrimSpace(f.SourceAssetID) == "" || len(f.SourceAssetID) > 64 {
		return false
	}
	for _, value := range []float64{f.X, f.Y, f.Width, f.Height} {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return false
		}
	}
	return f.X >= 0 && f.Y >= 0 && f.Width >= 0.01 && f.Height >= 0.01 && f.X+f.Width <= 1.000001 && f.Y+f.Height <= 1.000001
}

func artworkUploadDimensions(kind storage.ArtworkTargetKind, role string) (int64, int64) {
	switch kind {
	case storage.ArtworkTargetScene:
		if storage.ArtworkRole(role) == storage.ArtworkRoleBackdrop {
			return 1920, 1080
		}
		return 1280, 720
	case storage.ArtworkTargetMarker:
		return 640, 360
	default:
		return 640, 640
	}
}

func validateArtworkImage(data []byte) (string, error) {
	if len(data) == 0 || len(data) > maxArtworkUploadBytes {
		return "", storage.ErrArtworkInvalid
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 100000 || config.Height > 100000 {
		return "", storage.ErrArtworkInvalid
	}
	if config.Width > maxArtworkDecodedPixels/config.Height {
		return "", errArtworkTooLarge
	}
	switch format {
	case "jpeg":
		return ".jpg", nil
	case "png":
		return ".png", nil
	case "gif":
		return ".gif", nil
	default:
		return "", storage.ErrArtworkInvalid
	}
}

func writeManagedArtworkFile(root, relativePath string, data []byte) (bool, error) {
	path := filepath.Join(root, filepath.FromSlash(relativePath))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
		return false, err
	}
	return true, nil
}

func fetchRemoteArtwork(ctx context.Context, rawURL string) ([]byte, error) {
	parsed, err := validateArtworkRemoteURL(rawURL)
	if err != nil {
		return nil, err
	}
	transport := netguard.NewTransport()
	client := &http.Client{Transport: transport, Timeout: 15 * time.Second,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) >= 4 {
				return errArtworkRemoteInvalid
			}
			_, err := validateArtworkRemoteURL(request.URL.String())
			return err
		}}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, errArtworkRemoteInvalid
	}
	request.Header.Set("Accept", "image/jpeg,image/png,image/gif")
	response, err := client.Do(request)
	if err != nil {
		if errors.Is(err, errArtworkRemoteInvalid) {
			return nil, errArtworkRemoteInvalid
		}
		return nil, errArtworkRemoteFetch
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, errArtworkRemoteFetch
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxArtworkUploadBytes+1))
	if err != nil || len(data) > maxArtworkUploadBytes {
		return nil, errArtworkRemoteFetch
	}
	return data, nil
}

func validateArtworkRemoteURL(rawURL string) (*url.URL, error) {
	if len(rawURL) > 4096 {
		return nil, errArtworkRemoteInvalid
	}
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
		return nil, errArtworkRemoteInvalid
	}
	if ip, err := netip.ParseAddr(parsed.Hostname()); err == nil && !netguard.IsPublicAddr(ip) {
		return nil, errArtworkRemoteInvalid
	}
	return parsed, nil
}
