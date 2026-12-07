package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrateAdmin(t *testing.T) {
	old := GlobalConfig
	defer func() { GlobalConfig = old }()
	file := filepath.Join(t.TempDir(), "cfg.yml")
	password := strings.Repeat("口令", 40)
	if err := os.WriteFile(file, []byte("webui:\n  auth:\n    username: old-admin\n    passwd: "+password+"\ncustom: preserved\n"), 0600); err != nil {
		t.Fatal(err)
	}
	initial, err := LoadConfig(file)
	if err != nil || initial != "" {
		t.Fatal("migration", err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	a := CurrentAdmin()
	if a.TokenTTLMinutes != 0 || !a.Matches(password) || a.Matches(password+"x") || strings.Contains(string(data), password) || strings.Contains(string(data), "old-admin") || !strings.Contains(string(data), "custom: preserved") {
		t.Fatal("migration lost settings or exposed legacy credentials")
	}
	if _, err := LoadConfig(file); err != nil || CurrentAdmin() != a {
		t.Fatal("migration not idempotent", err)
	}
}
