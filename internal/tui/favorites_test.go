package tui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"mihomo-king/internal/api"
	"mihomo-king/internal/config"
)

func TestFavoritesPersistPerSubscriptionAndSwitchCurrentMember(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	s, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	s.ManagedTool = config.ToolMihomo
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s.SetBinary(binary)
	if err := os.WriteFile(s.PidFile(), fmt.Appendf(nil, "%d", os.Getpid()), 0o600); err != nil {
		t.Fatal(err)
	}
	s.Active = "one"
	s.Subscriptions = []config.Subscription{{Name: "one"}, {Name: "two"}}
	s.FavoriteNodes = []config.FavoriteNode{{Subscription: "two", Group: "Main", Node: "other"}}
	current := "previous"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/proxies":
			fmt.Fprintf(w, `{"proxies":{"Main":{"type":"Selector","now":%q,"all":["previous","saved"]}}}`, current)
		case r.Method == http.MethodPut && r.URL.Path == "/proxies/Main":
			var selection struct{ Name string }
			if err := json.NewDecoder(r.Body).Decode(&selection); err != nil {
				t.Error(err)
			}
			current = selection.Name
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	s.Controller = server.URL
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	m := New(s)
	m.screen, m.curGroup = screenNodes, "Main"
	m.groups = []api.Group{{Name: "Main", Type: "Selector", Now: "previous", All: []string{"saved"}}}
	m.showMembers(m.curGroup)
	m, cmd := press(m, keyRunes("f"))
	m, _ = press(m, cmd())
	saved, err := s.ReadSaved()
	if err != nil || len(saved.FavoriteNodes) != 2 {
		t.Fatalf("favorites did not persist: %v", err)
	}
	if row := m.nodes.SelectedItem().(item); row.title != "★ saved" {
		t.Fatalf("favorite marker = %q", row.title)
	}
	m, _ = m.switchScreen(screenDashboard)
	m, cmd = press(m, keyRunes("f"))
	m, _ = press(m, cmd())
	if got := m.favorites.rows; len(got) != 1 || got[0].Node != "saved" {
		t.Fatalf("favorites leaked across subscriptions: %+v", got)
	}
	m, cmd = press(m, tea.KeyMsg{Type: tea.KeyEnter})
	m, refresh := press(m, cmd())
	if m.favorites.open || refresh == nil || m.status.String() != "Main → saved" {
		t.Fatalf("favorite switch result = %q", m.status.String())
	}
	m, cmd = press(m, keyRunes("f"))
	m, _ = press(m, cmd())
	if row := m.favorites.list.SelectedItem().(item); row.title != "● saved" {
		t.Fatalf("current member marker = %q", row.title)
	}
	m, cmd = press(m, keyRunes("f"))
	m, _ = press(m, cmd())
	if len(m.favorites.rows) != 0 || len(m.settings.FavoriteNodes) != 1 {
		t.Fatalf("remove favorite removed the wrong scope: %+v", m.settings.FavoriteNodes)
	}
}
