package tui

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"mihomo-king/internal/api"
	"mihomo-king/internal/config"
)

func (m Model) updateNodes(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.settingsSaveBusy || m.nodeSwitchBusy {
		return m, nil
	}
	if m.editingTestURL {
		return m.updateTestURL(msg)
	}
	if k, ok := msg.(tea.KeyMsg); ok {
		if filterOwnsKey(m.nodes, k.String()) {
			var cmd tea.Cmd
			m.nodes, cmd = m.nodes.Update(msg)
			return m, cmd
		}
		if wrapListKey(&m.nodes, k.String()) {
			return m, nil
		}
		switch k.String() {
		case "esc":
			if m.curGroup != "" {
				m.curGroup = ""
				m.showGroups()
				return m, nil
			}
			return m.switchScreen(screenDashboard)
		case "enter":
			return m.nodesEnter()
		case "f":
			return m.toggleSelectedNodeFavorite()
		case "c":
			return m.chooseChainNode()
		case "x":
			if m.chainEntry != "" {
				m.chainEntry = ""
				m.setStatus("chain setup cancelled")
				return m, nil
			}
			if m.settings.ActiveChain() == nil {
				m.setStatus("chain is off")
				return m, nil
			}
			m.setStatus("clearing chain…")
			return m, setChainCmd(m.settings, nil)
		case "l":
			return m.testSelectedNode()
		case "a":
			return m.testCurrentGroup()
		case "u":
			m.editingTestURL = true
			m.testURLInput.SetValue(m.settings.TestURL)
			m.testURLInput.CursorEnd()
			return m, m.testURLInput.Focus()
		case "r":
			m.setStatus("reloading…")
			return m, loadGroupsCmd(m.settings)
		}
		if nm, cmd, handled := m.globalKey(k.String()); handled {
			return nm, cmd
		}
	}
	var cmd tea.Cmd
	m.nodes, cmd = m.nodes.Update(msg)
	return m, cmd
}

func (m Model) chooseChainNode() (tea.Model, tea.Cmd) {
	if m.curGroup == "" {
		m.setErr("open a group and choose an entry node")
		return m, nil
	}
	sel, ok := m.nodes.SelectedItem().(item)
	if !ok {
		return m, nil
	}
	if m.findGroup(sel.id) != nil || sel.id == "DIRECT" || sel.id == "REJECT" || sel.id == config.ChainNodeName {
		m.setErr("choose a concrete proxy node for the chain")
		return m, nil
	}
	if m.chainEntry == "" {
		m.chainEntry = sel.id
		m.setStatus("chain entry: %s; choose an exit node with c", sel.id)
		return m, nil
	}
	if m.chainEntry == sel.id {
		m.setErr("entry and exit must be different nodes")
		return m, nil
	}
	chain := &config.ProxyChain{Subscription: m.settings.Active, Entry: m.chainEntry, Exit: sel.id}
	m.chainEntry = ""
	m.setStatus("applying chain…")
	return m, setChainCmd(m.settings, chain)
}

func (m Model) updateTestURL(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyMsg); ok {
		switch k.String() {
		case "esc":
			m.editingTestURL = false
			m.testURLInput.Blur()
			m.setStatus("cancelled")
			return m, nil
		case "enter":
			raw := strings.TrimSpace(m.testURLInput.Value())
			if err := validateTestURL(raw); err != nil {
				m.setError(err)
				return m, nil
			}
			m.settings.TestURL = raw
			if err := m.settings.Save(); err != nil {
				m.setError(err)
				return m, nil
			}
			m.editingTestURL = false
			m.testURLInput.Blur()
			m.setStatus("test url saved")
			return m, nil
		}
	}
	var cmd tea.Cmd
	m.testURLInput, cmd = m.testURLInput.Update(msg)
	return m, cmd
}

func (m Model) nodesEnter() (tea.Model, tea.Cmd) {
	sel, ok := m.nodes.SelectedItem().(item)
	if !ok {
		return m, nil
	}
	if m.curGroup == "" {
		m.curGroup = sel.id
		m.showMembers(sel.id)
		return m, nil
	}
	if child := m.findGroup(sel.id); child != nil && child.Name != m.curGroup {
		if g := m.findGroup(m.curGroup); g != nil && isSelectorType(g.Type) {
			m.pendingGroup = child.Name
			m.nodeSwitchBusy = true
			m.setStatus("switching…")
			return m, selectNodeAndLoadGroupsCmd(m.settings, m.curGroup, child.Name)
		}
		m.curGroup = child.Name
		m.showMembers(child.Name)
		return m, nil
	}
	if g := m.findGroup(m.curGroup); g != nil && !isSelectorType(g.Type) {
		m.setErr("%s picks nodes automatically (%s); only select-type groups are switchable", m.curGroup, g.Type)
		return m, nil
	}
	m.setStatus("switching…")
	m.nodeSwitchBusy = true
	return m, selectNodeAndLoadGroupsCmd(m.settings, m.curGroup, sel.id)
}

func (m Model) testSelectedNode() (tea.Model, tea.Cmd) {
	if m.curGroup == "" {
		return m.testCurrentGroup()
	}
	sel, ok := m.nodes.SelectedItem().(item)
	if !ok {
		return m, nil
	}
	m.setStatus("testing %s…", sel.id)
	return m, testNodeCmd(m.settings, m.curGroup, sel.id)
}

func (m Model) testCurrentGroup() (tea.Model, tea.Cmd) {
	group := m.curGroup
	if group == "" {
		sel, ok := m.nodes.SelectedItem().(item)
		if !ok {
			return m, nil
		}
		group = sel.id
	}
	m.setStatus("testing %s…", group)
	return m, testGroupCmd(m.settings, group)
}

func (m *Model) findGroup(name string) *api.Group {
	for i := range m.groups {
		if m.groups[i].Name == name {
			return &m.groups[i]
		}
	}
	return nil
}

func (m *Model) openPendingGroupOrShowGroups() {
	if m.pendingGroup != "" {
		group, node := m.pendingGroup, m.pendingNode
		m.pendingGroup = ""
		m.pendingNode = ""
		if m.findGroup(group) != nil {
			m.curGroup = group
			m.showMembers(group)
			if node != "" {
				m.selectNodeItem(node)
			}
			return
		}
	}
	m.curGroup = ""
	m.showGroups()
}

func (m *Model) showGroups() {
	m.nodes.ResetFilter() // stale filter from the previous view would hide items
	items := make([]list.Item, 0, len(m.groups))
	for _, g := range m.groups {
		auto := ""
		if !isSelectorType(g.Type) {
			auto = m.tr("  ·  auto")
		}
		items = append(items, item{
			title: g.Name,
			desc:  m.tr("%s%s  ·  now: %s  ·  %d nodes", g.Type, auto, g.Now, len(g.All)),
			id:    g.Name,
		})
	}
	m.nodes.Title = m.tr("Proxy groups (%d)", len(m.groups))
	m.nodes.SetItems(items)
	m.nodes.ResetSelected()
}

func (m *Model) selectNodeItem(name string) {
	for i, it := range m.nodes.Items() {
		row, ok := it.(item)
		if ok && row.id == name {
			m.nodes.Select(i)
			return
		}
	}
}

func (m *Model) showMembers(group string) {
	g := m.findGroup(group)
	if g == nil {
		return
	}
	m.nodes.ResetFilter() // stale filter from the previous view would hide items
	items := make([]list.Item, 0, len(g.All))
	for _, name := range g.All {
		title := name
		if name == g.Now {
			title = "● " + name
		}
		if slices.Contains(m.settings.FavoriteNodes, config.FavoriteNode{Subscription: m.settings.Active, Group: group, Node: name}) {
			title = "★ " + title
		}
		items = append(items, item{title: title, desc: m.memberDescription(name), id: name})
	}
	m.nodes.Title = group
	if !isSelectorType(g.Type) {
		m.nodes.Title = m.tr("%s (%s — picks automatically)", group, g.Type)
	}
	m.nodes.SetItems(items)
	m.nodes.ResetSelected()
}

func isSelectorType(typ string) bool {
	return strings.EqualFold(typ, "selector") || strings.EqualFold(typ, "select")
}

func (m *Model) memberDescription(name string) string {
	if group := m.findGroup(name); group != nil {
		desc := m.tr("%s group  ·  now: %s  ·  %d nodes", group.Type, group.Now, len(group.All))
		if delay := m.delayDescription(name); delay != "" {
			desc += "  ·  " + delay
		}
		return desc
	}
	return m.delayDescription(name)
}

func (m Model) viewNodes() string {
	view := m.listView(m.nodes)
	if chain := m.settings.ActiveChain(); chain != nil {
		view = m.viewChain(chain) + "\n\n" + view
	} else if m.chainEntry != "" {
		view = m.tr("Chain entry: %s  ·  choose exit\n\n%s", m.chainEntry, view)
	}
	if !m.editingTestURL {
		return view
	}
	return fmt.Sprintf("%s\n\n%s\n%s",
		view,
		labelStyle.Render(m.tr("test url")),
		m.testURLInput.View())
}

func (m Model) viewChain(chain *config.ProxyChain) string {
	stages := []string{m.tr("Local"), m.tr("Entry"), m.tr("Exit"), m.tr("Target")}
	entry, exit := chain.Entry, chain.Exit
	connector := " ──▶ "
	if m.width > 0 {
		width := max(0, m.width-appStyle.GetHorizontalFrameSize())
		nameBudget := width - ansi.StringWidth(strings.Join(stages, "")) - 2 // spaces before the names
		entryWidth, exitWidth := ansi.StringWidth(entry), ansi.StringWidth(exit)
		if entryWidth+exitWidth+3*ansi.StringWidth(connector) > nameBudget {
			connector = "─▶"
		}
		available := max(0, nameBudget-3*ansi.StringWidth(connector))
		entryBudget := min(entryWidth, max(available/2, available-exitWidth))
		entry = ansi.Truncate(entry, entryBudget, "…")
		exit = ansi.Truncate(exit, available-entryBudget, "…")
	}
	if entry != "" {
		stages[1] += " " + entry
	}
	if exit != "" {
		stages[2] += " " + exit
	}
	return strings.Join(stages, labelStyle.Render(connector))
}

func (m *Model) applyDelayMsg(msg delayMsg) {
	if m.nodeDelays == nil {
		m.nodeDelays = map[string]int{}
	}
	for name, delay := range msg.delays {
		m.nodeDelays[name] = delay
	}
	if msg.group != "" && msg.group == m.curGroup {
		m.showMembers(msg.group)
	}
}

func (m *Model) delayDescription(name string) string {
	if m.nodeDelays == nil {
		return ""
	}
	delay, ok := m.nodeDelays[name]
	if !ok {
		return ""
	}
	if delay <= 0 {
		return m.tr("timeout")
	}
	return fmt.Sprintf("%d ms", delay)
}

func validateTestURL(raw string) error {
	if raw == "" {
		return message("test url required")
	}
	u, err := url.ParseRequestURI(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return message("invalid test url")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return message("test url must start with http:// or https://")
	}
	return nil
}
