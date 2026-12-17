package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCredentials(t *testing.T) {
	t.Setenv("VULTR_API_KEY", "test-key")
	t.Setenv("VULTR_API_KEY_FILE", "")
	if key, err := credentials(); err != nil || key != "test-key" {
		t.Fatal("environment")
	}
	file := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(file, []byte("file-key\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VULTR_API_KEY_FILE", file)
	if _, err := credentials(); err == nil {
		t.Fatal("ambiguous source")
	}
	t.Setenv("VULTR_API_KEY", "")
	if key, err := credentials(); err != nil || key != "file-key" {
		t.Fatal("secret file")
	}
}
