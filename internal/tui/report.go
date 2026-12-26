package tui

import (
	"strings"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"mihomo-king/internal/mihomo"
)

type diagnosticsMsg []mihomo.Diagnostic

type report struct {
	title   text
	pending text
	help    text
	lines   []text
	offset  int
}

func (m Model) reportViewport() viewport.Model {
	wrap := func(line string) string {
		if m.width > 4 {
			return ansi.Wrap(line, m.width-4, "")
		}
		return line
	}
	var body strings.Builder
	body.WriteString(titleStyle.Render(wrap(m.render(m.report.title))) + "\n")
	help := m.tr("↑/↓ scroll · ctrl+l language")
	if m.report.pending.key == "" {
		if m.report.help.key != "" {
			help += " · " + m.render(m.report.help)
		} else {
			help += " · " + m.tr("esc back")
		}
	}
	body.WriteString(dimStyle.Render(wrap(help)) + "\n")
	if m.report.pending.key != "" {
		body.WriteString("\n" + wrap(m.render(m.report.pending)) + "\n")
	}
	for _, row := range m.report.lines {
		body.WriteString("\n" + wrap(m.render(row)))
	}
	page := appStyle.Render(body.String())
	width, height := lipgloss.Size(page)
	if m.width > 0 {
		width = min(width, m.width)
	}
	if m.height > 0 {
		height = min(height, m.height)
	}
	v := viewport.New(width, height)
	v.SetContent(page)
	v.SetYOffset(m.report.offset)
	return v
}

func (m Model) updateReport(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyMsg); ok {
		switch k.String() {
		case "enter":
			if m.report.pending.key == "" && len(m.subPreviews) > 0 {
				return m.saveSubPreviews()
			}
		case "esc":
			m.stopBatch()
			if m.report.pending.key == "" {
				m.report = report{}
				m.subBatch = false
				m.subPreviews = nil
			}
		case "q":
			m.stopBatch()
			return m, tea.Quit
		default:
			v, cmd := m.reportViewport().Update(k)
			m.report.offset = v.YOffset
			return m, cmd
		}
	}
	return m, nil
}
