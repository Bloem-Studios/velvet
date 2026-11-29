package deployment

import (
	"os"
	"strings"
	"testing"
)

func TestOptionalS3OverlayKeepsStorageCredentialsOnlyOnServer(t *testing.T) {
	payload, err := os.ReadFile("../../deploy/compose/storage-s3.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	overlay := string(payload)
	for _, required := range []string{"  velvet-server:", "VELVET_ASSET_STORAGE:", "VELVET_S3_BUCKET:", "VELVET_S3_REGION:", "VELVET_S3_ALLOW_HTTP: \"false\"", "AWS_SHARED_CREDENTIALS_FILE: /run/secrets/velvet-s3-credentials"} {
		if !strings.Contains(overlay, required) {
			t.Errorf("missing S3 deployment boundary: %s", required)
		}
	}
	for _, forbidden := range []string{"  velvet-web:", "ports:", "AWS_SECRET_ACCESS_KEY:", "AWS_ACCESS_KEY_ID:"} {
		if strings.Contains(overlay, forbidden) {
			t.Errorf("S3 overlay crosses deployment boundary: %s", forbidden)
		}
	}
}
