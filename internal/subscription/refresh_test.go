package subscription

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mihomo-king/internal/config"
)

func TestRefreshRestoresCacheWhenSettingsSaveFails(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	s, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "nodes.txt")
	if err := os.WriteFile(src, []byte("trojan://password@node.example:443#new-node\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.Subscriptions = []config.Subscription{{Name: "sub", Path: src, NeedsUpdate: true}}
	cache := s.SubPath("sub")
	if err := os.WriteFile(cache, []byte("previous body"), 0o600); err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(s.AppDir(), "settings.yaml")
	if err := os.Remove(settingsPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(settingsPath, 0o700); err != nil {
		t.Fatal(err)
	}

	if _, err := Refresh(s, "sub"); err == nil || !strings.Contains(err.Error(), "save subscription settings") {
		t.Fatalf("refresh error = %v", err)
	}
	body, err := os.ReadFile(cache)
	if err != nil || string(body) != "previous body" || !s.Subscriptions[0].NeedsUpdate {
		t.Fatalf("previous body and metadata lost: %q, %v, %+v", body, err, s.Subscriptions[0])
	}
}
