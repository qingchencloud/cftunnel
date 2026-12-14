package config

import (
	"os"
	"strings"
	"testing"
)

func TestCloudEditPreservesDiskCredentials(t *testing.T) {
	// Override the initialized config path only for this isolated test.
	old := Dir()
	dirPath = t.TempDir()
	t.Cleanup(func() { dirPath = old })
	t.Setenv("CFTUNNEL_API_TOKEN", "only-in-env-cloud")
	t.Setenv("CFTUNNEL_ACCOUNT_ID", "only-in-env-account")
	t.Setenv("CFTUNNEL_RELAY_TOKEN", "only-in-env-relay")
	initial := "auth:\n  api_token: original\nroutes:\n- name: app\n  hostname: app.example.test\n  service: http://localhost:1234\n"
	if err := os.WriteFile(Path(), []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, auth, err := LoadForCloudEdit()
	if err != nil {
		t.Fatal(err)
	}
	if auth.APIToken != "only-in-env-cloud" || auth.AccountID != "only-in-env-account" || cfg.Routes[0].Disabled {
		t.Fatal("incorrect env overlay or legacy route state")
	}
	cfg.Routes[0].Disabled = true
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(Path())
	if err != nil || strings.Contains(string(data), "only-in-env") {
		t.Fatal("unreadable config or environment credential persisted")
	}
	updated, _, err := LoadForCloudEdit()
	if err != nil || !updated.Routes[0].Disabled || updated.Auth.APIToken != "original" {
		t.Fatal("state or original credentials not saved")
	}
}
