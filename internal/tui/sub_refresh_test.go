package tui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"mihomo-king/internal/config"
	"mihomo-king/internal/subscription"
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
	if err := m.settings.Save(); err != nil {
		t.Fatal(err)
	}
	m.checkedSubs = map[string]bool{"broken": true, "import": true, "empty": true, localRowPrefix + "local": true}
	m.reloadSubs()

	m, cmd := press(m, keyRunes("U"))
	if cmd == nil || !strings.Contains(m.View(), "Reading subscriptions (0/3 complete)") {
		t.Fatal("batch did not start with a progress report")
	}
	cmds := cmd().(tea.BatchMsg)
	if len(cmds) != 3 {
		t.Fatal("expected three concurrent reads")
	}
	for attempt := range 3 {
		m, cmd = press(m, cmds[2-attempt]())
		if attempt == 1 {
			_, early := press(m, tea.KeyMsg{Type: tea.KeyEnter})
			if early != nil {
				t.Fatal("batch allowed saving before all previews completed")
			}
		}
	}
	if cmd != nil || m.report.pending.key != "" {
		t.Fatal("batch preview did not finish")
	}
	if len(m.subPreviews) != 2 || m.subPreviews[0].name != "import" || m.subPreviews[1].name != "empty" {
		t.Fatal("out-of-order preview")
	}
	cached, err := os.ReadFile(m.settings.SubPath("import"))
	if err != nil || string(cached) != "cached" {
		t.Fatalf("preview wrote the cache: %q, %v", cached, err)
	}
	m, cmd = press(m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("batch confirmation did not save")
	}
	m, _ = press(m, cmd())
	for _, want := range []string{"Failed to preview broken", "updated import", "Skipped empty", "Skipped local"} {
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

func TestCancelBatchAndIgnoreLateResults(t *testing.T) {
	m := editableSubsTestModel(t)
	started := make(chan struct{}, 8)
	stopped := make(chan struct{}, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
		stopped <- struct{}{}
	}))
	defer srv.Close()
	defer srv.CloseClientConnections()
	m.checkedSubs = map[string]bool{}
	for i := range 6 {
		name := fmt.Sprintf("sub%d", i)
		m.settings.Subscriptions = append(m.settings.Subscriptions, config.Subscription{Name: name, URL: srv.URL})
		m.checkedSubs[name] = true
	}
	if err := m.settings.Save(); err != nil {
		t.Fatal(err)
	}
	m.reloadSubs()
	m, cmd := press(m, keyRunes("U"))
	cmds := cmd().(tea.BatchMsg)
	if len(cmds) != 4 {
		t.Fatalf("started %d", len(cmds))
	}
	late := make(chan tea.Msg, len(cmds))
	for _, run := range cmds {
		go func() { late <- run() }()
	}
	wait := func(ch chan struct{}) {
		t.Helper()
		for range cmds {
			select {
			case <-ch:
			case <-time.After(3 * time.Second):
				t.Fatal("request did not start or stop")
			}
		}
	}
	wait(started)
	m, _ = press(m, tea.KeyMsg{Type: tea.KeyEsc})
	wait(stopped)
	if m.subBusy || m.batch != nil || len(m.checkedSubs) != 6 || m.report.title.key != "" {
		t.Fatal("cancel did not restore selection")
	}
	m, _ = press(m, keyRunes("U"))
	for range cmds {
		m, cmd = press(m, <-late)
		if cmd != nil || !m.subBusy || m.batch.completed != 0 {
			t.Fatal("late result affected new batch")
		}
	}
	m.stopBatch()
}

func TestSubscriptionErrorLanguage(t *testing.T) {
	for code, want := range map[int]string{401: "凭据", 403: "凭据", 429: "频繁", 503: "服务商", 404: "订阅地址"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) }))
		_, err := subscription.Download(srv.URL)
		srv.Close()
		if err == nil {
			t.Fatal("expected HTTP error")
		}
		msg := subChangeError(err)
		if !strings.Contains(msg.render(config.LanguageChinese), want) || msg.String() != err.Error() {
			t.Errorf("status %d: %v", code, msg)
		}
	}
}
