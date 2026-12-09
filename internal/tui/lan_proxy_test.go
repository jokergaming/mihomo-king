package tui

import (
	"net/netip"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"mihomo-king/internal/config"
)

func TestLANProxyToggleAndExport(t *testing.T) {
	m := editableSubsTestModel(t)
	m.screen = screenSettings
	m = enterSettingsMenu(t, m, menuNetwork)
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	for _, enabled := range []bool{true, false} {
		selectSettingsRow(t, &m, settingLANProxy)
		next, cmd := press(m, enter)
		if cmd == nil || !next.settingsSaveBusy || next.settings.LANProxyEnabled() == enabled {
			t.Fatalf("setting should change only after saving")
		}
		m, _ = press(next, cmd())
		saved, err := config.Load()
		if err != nil {
			t.Fatal(err)
		}
		if m.settings.LANProxyEnabled() != enabled || saved.LANProxyEnabled() != enabled || m.statusErr {
			t.Fatalf("LAN sharing did not persist at %t: %s", enabled, m.status)
		}
		m, _ = press(m, lanProxyMsg{address: netip.MustParseAddr("192.168.42.10"), port: 19876, running: true})
		m, _ = press(m, tea.WindowSizeMsg{Width: 90, Height: 24})
		const export = "export http_proxy=http://192.168.42.10:19876 https_proxy=http://192.168.42.10:19876"
		if strings.Contains(m.View(), export) != enabled {
			t.Fatalf("unexpected export visibility for enabled=%t", enabled)
		}
		if enabled {
			m, _ = press(m, tea.WindowSizeMsg{Width: 54, Height: 16})
			view := m.View()
			if !strings.Contains(view, "export http_proxy=http://192.168.42.10:19876 &&") ||
				!strings.Contains(view, "export https_proxy=http://192.168.42.10:19876") || lipgloss.Height(view) > m.height {
				t.Fatalf("export does not fit in narrow settings:\n%s", view)
			}
		}
	}
}
