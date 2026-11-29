package config

import (
	"os"
	"testing"
)

func TestManagedStorageConfigurationDefaultsLocalAndValidatesS3(t *testing.T) {
	for _, name := range []string{"VELVET_ASSET_STORAGE", "VELVET_S3_BUCKET", "VELVET_S3_REGION", "VELVET_S3_ENDPOINT", "VELVET_S3_PREFIX", "VELVET_S3_PATH_STYLE", "VELVET_S3_ALLOW_HTTP"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := Load()
	if err != nil || cfg.AssetStorage.Backend != "local" {
		t.Fatalf("default: %v %v", cfg.AssetStorage, err)
	}
	t.Setenv("VELVET_ASSET_STORAGE", "s3")
	if _, err := Load(); err == nil {
		t.Fatal("missing bucket accepted")
	}
	t.Setenv("VELVET_S3_BUCKET", "velvet-assets")
	t.Setenv("VELVET_S3_REGION", "us-east-1")
	t.Setenv("VELVET_S3_PREFIX", "production/artwork")
	t.Setenv("VELVET_S3_ENDPOINT", "https://objects.example.test")
	t.Setenv("VELVET_S3_PATH_STYLE", "true")
	cfg, err = Load()
	if err != nil || cfg.AssetStorage.Bucket != "velvet-assets" || !cfg.AssetStorage.PathStyle {
		t.Fatalf("S3: %v %v", cfg.AssetStorage, err)
	}
	t.Setenv("VELVET_S3_ENDPOINT", "http://objects.example.test")
	if _, err := Load(); err == nil {
		t.Fatal("unencrypted storage accepted without opt-in")
	}
	t.Setenv("VELVET_S3_ALLOW_HTTP", "true")
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VELVET_S3_PREFIX", "../other")
	if _, err := Load(); err == nil {
		t.Fatal("traversing prefix accepted")
	}
	t.Setenv("VELVET_S3_PREFIX", "artwork")
	t.Setenv("VELVET_S3_PATH_STYLE", "maybe")
	if _, err := Load(); err == nil {
		t.Fatal("invalid bool accepted")
	}
}
