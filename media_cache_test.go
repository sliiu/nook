package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestValidateAssetURL(t *testing.T) {
	if _, _, err := validateAssetURL("http://example.com/a.mp4"); err == nil {
		t.Fatal("expected http url to be rejected")
	}
	if _, _, err := validateAssetURL("https://127.0.0.1/a.mp4"); err == nil {
		t.Fatal("expected loopback url to be rejected")
	}
	key, clean, err := validateAssetURL("https://open-source.sliiu.app/nook/cat-2027.mp4")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.HasSuffix(key, ".mp4") || clean != "https://open-source.sliiu.app/nook/cat-2027.mp4" {
		t.Fatalf("unexpected key=%q clean=%q", key, clean)
	}
}

func TestMediaCacheHasCached(t *testing.T) {
	dir := t.TempDir()
	mc := newMediaCache(dir)
	mc.minBytes = 16

	key, _, err := validateAssetURL("https://open-source.sliiu.app/nook/cat-2027.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if mc.hasCached(key) {
		t.Fatal("expected empty cache initially")
	}
	if err := os.WriteFile(mc.filePath(key), bytes.Repeat([]byte("X"), 32), 0o644); err != nil {
		t.Fatal(err)
	}
	if !mc.hasCached(key) {
		t.Fatal("expected cached file to be detected")
	}
	mc.Close()
}
