package httpapi

import "testing"

// A provider studio logo is a PNG, served as one so a browser
// keeps its transparency; the JPEG thumbnails are served as before. The
// types come from Go's built-in table, so a distroless image with no
// mime.types file serves them the same.
func TestGeneratedContentTypeServesPNGLogosAndJPEGThumbnails(t *testing.T) {
	for key, want := range map[string]string{
		"logo-asset.png":  "image/png",
		"cover-asset.jpg": "image/jpeg",
		"seek.vtt":        "text/vtt; charset=utf-8",
	} {
		if got := generatedContentType(key); got != want {
			t.Fatalf("generatedContentType(%q) = %q, want %q", key, got, want)
		}
	}
}
