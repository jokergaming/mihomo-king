package tui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"mihomo-king/internal/config"
)

func TestBatchSubRefreshKeepsFailuresSelectedAndCached(t *testing.T) {
	m := editableSubsTestModel(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/empty" {
			fmt.Fprintln(w, "proxies: []")
			return
		}
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	src := filepath.Join(t.TempDir(), "nodes.txt")
	if err := os.WriteFile(src, []byte("trojan://password@node.example:443#new-node\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.settings.SubscriptionGroups = []string{"other"}
	m.settings.Subscriptions = []config.Subscription{
		{Name: "broken", URL: srv.URL + "/broken", ViewGroup: "other"},
		{Name: "import", Path: src, ViewOrder: 7, NeedsUpdate: true},
		{Name: "empty", URL: srv.URL + "/empty"},
	}
	m.settings.LocalNodes = []config.LocalNode{{Name: "local", Link: "socks5://127.0.0.1:1080"}}
	m.settings.Active = "import"
	for _, sub := range m.settings.Subscriptions {
		if err := os.WriteFile(m.settings.SubPath(sub.Name), []byte("cached"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m.checkedSubs = map[string]bool{"broken": true, "import": true, "empty": true, localRowPrefix + "local": true}
	m.reloadSubs()

	m, cmd := press(m, keyRunes("U"))
	if cmd == nil || !strings.Contains(m.View(), "Updating broken") {
		t.Fatal("batch did not start with a progress report")
	}
	for range 3 {
		if cmd == nil {
			t.Fatal("batch stopped before all subscriptions were attempted")
		}
		m, cmd = press(m, cmd())
	}
	if cmd != nil || m.report.pending.key != "" {
		t.Fatal("batch did not finish")
	}
	for _, want := range []string{"Failed to update broken", "updated import", "Skipped empty", "Skipped local"} {
		if !strings.Contains(m.View(), want) {
			t.Errorf("report missing %q", want)
		}
	}
	m, _ = press(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.report.title.key != "" || !m.checkedSubs["broken"] || !m.checkedSubs["empty"] || m.checkedSubs["import"] {
		t.Fatalf("retry selection after closing report: %v", m.checkedSubs)
	}
	reloaded, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	imported, _ := reloaded.FindSub("import")
	if imported == nil || imported.ViewOrder != 7 || imported.NeedsUpdate || imported.UpdatedAt == "" || reloaded.Active != "import" {
		t.Fatalf("saved metadata = %+v, active = %q", imported, reloaded.Active)
	}
	for name, want := range map[string]string{"broken": "cached", "empty": "cached", "import": "new-node"} {
		body, err := os.ReadFile(reloaded.SubPath(name))
		if err != nil || !strings.Contains(string(body), want) {
			t.Errorf("cache for %s: %q, %v", name, body, err)
		}
	}
}
