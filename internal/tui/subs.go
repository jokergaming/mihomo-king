package tui

import (
	"cmp"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"mihomo-king/internal/config"
	"mihomo-king/internal/subscription"
)

func (m Model) updateSubs(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.settingsSaveBusy || m.subBusy {
		return m, nil
	}
	if m.historyName != "" {
		return m.updateSubHistory(msg)
	}
	if m.updatePrompt != "" {
		return m.updateSourcePrompt(msg)
	}
	if m.editingSub {
		return m.updateEditForm(msg)
	}
	if m.addForm != addNone {
		return m.updateAddForm(msg)
	}
	if k, ok := msg.(tea.KeyMsg); ok {
		if m.sortSubs {
			return m.updateSortMenu(k)
		}
		if filterOwnsKey(m.subs, k.String()) {
			var cmd tea.Cmd
			m.subs, cmd = m.subs.Update(msg)
			return m, cmd
		}
		if wrapListKey(&m.subs, k.String()) {
			return m, nil
		}
		if len(m.movingSubs) > 0 {
			return m.updateMoveSub(k)
		}
		sel, _ := m.subs.SelectedItem().(item)
		folder, isFolder := strings.CutPrefix(sel.id, folderRowPrefix)
		switch k.String() {
		case "K", "shift+up":
			return m.reorderSub(sel.id, -1)
		case "J", "shift+down":
			return m.reorderSub(sel.id, 1)
		case "ctrl+a":
			m.toggleVisibleSubs()
			return m, nil
		case " ":
			if sel.id != "" && !isFolder {
				if m.checkedSubs == nil {
					m.checkedSubs = make(map[string]bool)
				}
				if m.checkedSubs[sel.id] {
					delete(m.checkedSubs, sel.id)
				} else {
					m.checkedSubs[sel.id] = true
				}
				m.reloadSubs()
				m.focusSub(sel.id)
			}
			return m, nil
		case "m":
			return m.startSubMove(sel.id)
		case "U":
			if m.coreBusy {
				m.setStatus("core operation in progress…")
				return m, nil
			}
			return m.beginBatchSubRefresh()
		case "s":
			m.subFocus = sel.id
			m.subReturnFilter = m.subs.FilterValue()
			m.sortSubs = true
			m.subs.ResetFilter()
			m.reloadSubs()
			m.focusSub(m.settings.SubscriptionSort)
			return m, nil
		case "t":
			m.subFocus = sel.id
			tree := !m.settings.SubscriptionTree
			if tree {
				m.revealSubFolder(m.subFolder)
			} else {
				m.subFolder = m.subParent(sel.id)
			}
			return m.savePreference(subDisplayPreference, func(s *config.Settings) { s.SubscriptionTree = tree })
		case "esc":
			if len(m.checkedSubs) > 0 && (m.subTree() || m.subFolder == "") {
				clear(m.checkedSubs)
				m.reloadSubs()
				return m, nil
			}
		}
		if m.subTree() {
			switch k.String() {
			case "left", "right":
				m.treeArrow(sel, k.String())
				return m, nil
			case "enter":
				if isFolder {
					m.toggleBranch(folder)
					return m, nil
				}
			case "a", "i", "n", "f":
				m.subFolder = m.subParent(sel.id)
				if isFolder {
					m.subFolder = folder
					m.revealSubFolder(folder)
				}
			case "esc", "backspace":
				return m.switchScreen(screenDashboard)
			}
		}
		if isFolder {
			switch k.String() {
			case "enter":
				m.openSubFolder(folder)
				return m, nil
			case "d":
				return m.deleteSubFolder(folder)
			case "e", "u":
				return m, nil
			}
		}
		switch k.String() {
		case "f":
			return m.openAddForm(addSubGroup)
		case "a":
			return m.openAddForm(addSub)
		case "i":
			return m.openAddForm(addFile)
		case "n":
			return m.openAddForm(addNode)
		case "e":
			return m.openEditForm()
		case "u":
			return m.updateSelectedSub()
		case "h":
			return m.openSubHistory(sel.id)
		case "d":
			return m.deleteSelectedSub()
		case "enter":
			return m.activateSelectedSub()
		case "esc", "backspace":
			if m.subFolder != "" {
				m.leaveSubFolder()
				return m, nil
			}
			return m.switchScreen(screenDashboard)
		}
		if nm, cmd, handled := m.globalKey(k.String()); handled {
			return nm, cmd
		}
	}
	var cmd tea.Cmd
	m.subs, cmd = m.subs.Update(msg)
	return m, cmd
}

func (m Model) openEditForm() (tea.Model, tea.Cmd) {
	sel, ok := m.subs.SelectedItem().(item)
	if !ok {
		m.setErr("no item selected")
		return m, nil
	}
	m.editID = sel.id
	m.editStage = 0
	m.editingSub = true
	m.editLocal = false
	name, source := "", ""
	if localName, local := localNodeID(sel.id); local {
		node, _ := m.settings.FindLocalNode(localName)
		if node == nil {
			m.editingSub = false
			m.setErr("local node no longer exists")
			return m, nil
		}
		m.editLocal = true
		name, source = node.Name, node.Link
		m.urlInput.Placeholder = m.tr("node link")
	} else {
		sub, _ := m.settings.FindSub(sel.id)
		if sub == nil {
			m.editingSub = false
			m.setErr("subscription no longer exists")
			return m, nil
		}
		name, source = sub.Name, sub.URL
		if sub.Path != "" {
			source = sub.Path
		}
		m.urlInput.Placeholder = m.tr("HTTP(S) URL or file path")
	}
	m.nameInput.SetValue(name)
	m.editSource = source
	m.nameInput.CursorEnd()
	m.urlInput.SetValue(source)
	m.urlInput.CursorEnd()
	m.urlInput.Blur()
	return m, m.nameInput.Focus()
}

func (m Model) editSourceIsFile() bool {
	return subscription.IsLocalPath(m.urlInput.Value())
}

func (m Model) updateEditForm(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyMsg); ok {
		switch k.String() {
		case "esc":
			m.editingSub = false
			m.setStatus("cancelled")
			return m, nil
		case "tab":
			if m.editStage == 1 && !m.editLocal && m.editSourceIsFile() {
				return m, completePathCmd(m.urlInput.Value())
			}
		case "enter":
			name := strings.TrimSpace(m.nameInput.Value())
			if m.editLocal {
				if name == "" {
					m.setErr("node name required")
					return m, nil
				}
			} else {
				if err := config.ValidateSubName(name); err != nil {
					m.setError(err)
					return m, nil
				}
			}
			if m.editStage == 0 {
				m.editStage = 1
				m.nameInput.Blur()
				return m, m.urlInput.Focus()
			}
			source := strings.TrimSpace(m.urlInput.Value())
			if source == "" {
				m.setErr("source required")
				return m, nil
			}
			oldName := m.editID
			if m.editLocal {
				oldName, _ = localNodeID(oldName)
			}
			if name == oldName && source == m.editSource {
				m.editingSub = false
				m.setStatus("unchanged")
				return m, nil
			}
			m.editingSub = false
			m.setStatus("saving %s…", name)
			if m.editLocal {
				return m.runSubOperation(editLocalNodeCmd(m.settings, oldName, name, source))
			}
			return m.runSubOperation(editSubCmd(m.settings, m.editID, name, source))
		}
	}
	in := &m.nameInput
	if m.editStage == 1 {
		in = &m.urlInput
	}
	var cmd tea.Cmd
	*in, cmd = in.Update(msg)
	return m, cmd
}

func (m Model) updateSourcePrompt(msg tea.Msg) (tea.Model, tea.Cmd) {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	switch k.String() {
	case "y", "Y":
		name := m.updatePrompt
		m.updatePrompt = ""
		return m.beginSubPreview(name, "")
	case "n", "N", "esc":
		m.updatePrompt = ""
		m.setStatus("current content kept; update pending")
	}
	return m, nil
}

func (m Model) openAddForm(form addForm) (tea.Model, tea.Cmd) {
	m.addForm = form
	m.addStage = 0
	m.nameInput.Reset()
	m.urlInput.Reset()
	m.nameInput.Blur()
	m.urlInput.Blur()
	switch form {
	case addSubGroup:
		m.nameInput.Placeholder = m.tr("group name")
	case addSub:
		m.nameInput.Placeholder = m.tr("name (e.g. provider-a)")
		m.urlInput.Placeholder = "https://example.com/sub.yaml"
	case addFile:
		m.nameInput.Placeholder = m.tr("defaults to the file name")
		m.urlInput.Placeholder = "~/Downloads/sub.yaml"
	case addNode:
		m.urlInput.Placeholder = "vless://, vmess://, ss://, trojan://, hy2://, socks5://, http://"
	}
	cmd := m.addInput().Focus()
	return m, cmd
}

// addInput returns the input the open form is editing: the subscription form
// asks name then url, the file form path then name, the node form a link.
func (m *Model) addInput() *textinput.Model {
	if m.addForm == addSubGroup || m.addForm == addSub && m.addStage == 0 || m.addForm == addFile && m.addStage == 1 {
		return &m.nameInput
	}
	return &m.urlInput
}

func (m Model) updateAddForm(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyMsg); ok {
		switch k.String() {
		case "esc":
			m.addForm = addNone
			m.setStatus("cancelled")
			return m, nil
		case "tab":
			if m.addForm == addFile && m.addStage == 0 {
				return m, completePathCmd(m.urlInput.Value())
			}
		case "enter":
			switch m.addForm {
			case addSubGroup:
				return m.createSubFolder()
			case addNode:
				rawLink := strings.TrimSpace(m.urlInput.Value())
				if rawLink == "" {
					m.setErr("node link required")
					return m, nil
				}
				m.addForm = addNone
				m.setStatus("adding local node…")
				return m.runSubOperation(addLocalNodeCmd(m.settings, rawLink, m.subFolder))
			case addFile:
				return m.fileFormEnter()
			}
			if m.addStage == 0 {
				if strings.TrimSpace(m.nameInput.Value()) == "" {
					m.setErr("name required")
					return m, nil
				}
				m.addStage = 1
				m.nameInput.Blur()
				return m, m.urlInput.Focus()
			}
			name := strings.TrimSpace(m.nameInput.Value())
			if err := config.ValidateSubName(name); err != nil {
				m.setError(err)
				return m, nil
			}
			rawURL := strings.TrimSpace(m.urlInput.Value())
			if rawURL == "" {
				m.setErr("url required")
				return m, nil
			}
			m.addForm = addNone
			if sub, _ := m.settings.FindSub(name); sub != nil {
				return m.beginSubPreview(name, rawURL)
			}
			if subscription.IsLocalPath(rawURL) {
				m.setStatus("importing %s…", name)
				return m.runSubOperation(importFileCmd(name, rawURL, m.settings.SubPath(name), m.subFolder))
			}
			m.setStatus("downloading %s…", name)
			return m.runSubOperation(downloadCmd(name, rawURL, m.settings.SubPath(name), m.subFolder))
		}
	}
	in := m.addInput()
	var cmd tea.Cmd
	*in, cmd = in.Update(msg)
	return m, cmd
}

// fileFormEnter advances the import form: the file path first, then a name
// that defaults to the file's base name.
func (m Model) fileFormEnter() (tea.Model, tea.Cmd) {
	rawPath := strings.TrimSpace(m.urlInput.Value())
	if rawPath == "" {
		m.setErr("file path required")
		return m, nil
	}
	if m.addStage == 0 {
		m.addStage = 1
		m.nameInput.SetValue(nameFromPath(rawPath))
		m.nameInput.CursorEnd()
		m.urlInput.Blur()
		cmd := m.nameInput.Focus()
		return m, cmd
	}
	name := strings.TrimSpace(m.nameInput.Value())
	if err := config.ValidateSubName(name); err != nil {
		m.setError(err)
		return m, nil
	}
	m.addForm = addNone
	if sub, _ := m.settings.FindSub(name); sub != nil {
		return m.beginSubPreview(name, rawPath)
	}
	m.setStatus("importing %s…", name)
	return m.runSubOperation(importFileCmd(name, rawPath, m.settings.SubPath(name), m.subFolder))
}

func (m Model) updateSelectedSub() (tea.Model, tea.Cmd) {
	sel, ok := m.subs.SelectedItem().(item)
	if !ok {
		m.setErr("no subscription selected")
		return m, nil
	}
	if localName, ok := localNodeID(sel.id); ok {
		m.setErr("local node %s has no remote update", localName)
		return m, nil
	}
	return m.beginSubPreview(sel.id, "")
}

type subDeletedMsg struct {
	name    string
	deleted bool
	err     error
}

func (m Model) deleteSelectedSub() (tea.Model, tea.Cmd) {
	sel, ok := m.subs.SelectedItem().(item)
	if !ok {
		return m, nil
	}
	if localName, ok := localNodeID(sel.id); ok {
		if !m.settings.RemoveLocalNode(localName) {
			return m, nil
		}
		if err := m.settings.Save(); err != nil {
			m.setError(err)
			return m, nil
		}
		m.reloadSubs()
		m.setStatus("deleted local node %s", localName)
		return m.runSubOperation(reloadRuntimeConfigCmd(m.settings, message("local node deleted")))
	}
	settings := *m.settings
	return m.runSubOperation(func() tea.Msg {
		err := subscription.Delete(&settings, sel.id)
		sub, _ := settings.FindSub(sel.id)
		return subDeletedMsg{name: sel.id, deleted: sub == nil, err: err}
	})
}

func (m Model) activateSelectedSub() (tea.Model, tea.Cmd) {
	sel, ok := m.subs.SelectedItem().(item)
	if !ok {
		return m, nil
	}
	if localName, ok := localNodeID(sel.id); ok {
		m.screen = screenNodes
		m.pendingGroup = config.LocalGroupName
		m.pendingNode = localName
		m.setStatus("opening local node %s…", localName)
		return m, loadGroupsCmd(m.settings)
	}
	m.setStatus("activating %s…", sel.id)
	return m.runSubOperation(switchSubCmd(m.settings, sel.id))
}

func (m Model) subListSize() (int, int) {
	// Reserve a line for the active subscription and a gap above the list.
	return max(1, m.width-appStyle.GetHorizontalFrameSize()), max(3, m.height-8-2)
}

func (m Model) viewSubs() string {
	return m.activeSubBanner() + "\n\n" + m.viewSubContent()
}

func (m Model) activeSubBanner() string {
	width := m.subs.Width()
	name := m.settings.Active
	if name == "" {
		return dimStyle.MaxWidth(width).Render("○ " + m.tr("No active subscription"))
	}

	badge := " ● " + m.tr("Active subscription") + " "
	if width > 0 && ansi.StringWidth(badge)+1+ansi.StringWidth(name) > width {
		badge = "●"
	}
	line := okStyle.Bold(true).Reverse(true).Render(badge) + " " + lipgloss.NewStyle().Bold(true).Render(name)
	if width > 0 && lipgloss.Width(line) > width {
		return ansi.Truncate(line, width, "…")
	}
	if folder := m.subParent(name); folder != "" {
		path := "  │  " + m.subFolderPath(folder)
		if width == 0 || lipgloss.Width(line)+ansi.StringWidth(path) <= width {
			line += labelStyle.Render(path)
		}
	}
	return line
}

func (m Model) viewSubContent() string {
	if m.historyName != "" {
		history := m.historyList
		history.Title = m.tr("Subscription history · %s", m.historyName)
		return m.listView(history)
	}
	if m.updatePrompt != "" {
		return titleStyle.Render(m.tr("Update subscription now?")) + "\n\n" +
			"  " + m.updatePrompt + "\n\n" +
			dimStyle.Render(m.tr("  Current content stays in use until an update succeeds."))
	}
	if m.editingSub {
		title := m.tr("Edit subscription")
		sourceLabel := m.tr("source: ")
		if m.editLocal {
			title = m.tr("Edit local node")
			sourceLabel = m.tr("link:   ")
		}
		return titleStyle.Render(title) + "\n\n" +
			m.tr("  name:   ") + m.nameInput.View() + "\n" +
			"  " + sourceLabel + m.urlInput.View()
	}
	switch m.addForm {
	case addSubGroup:
		return titleStyle.Render(m.tr("New group in %s", m.subFolderTitle())) + "\n\n" + m.nameInput.View()
	case addNode:
		return titleStyle.Render(m.tr("Add local node")) + "\n\n" +
			m.tr("  link: ") + m.urlInput.View()
	case addSub:
		return titleStyle.Render(m.tr("Add subscription")) + "\n\n" +
			m.tr("  name: ") + m.nameInput.View() + "\n" +
			m.tr("  url:  ") + m.urlInput.View()
	case addFile:
		return titleStyle.Render(m.tr("Import subscription file")) + "\n\n" +
			m.tr("  file: ") + m.urlInput.View() + "\n" +
			m.tr("  name: ") + m.nameInput.View() + "\n\n" +
			dimStyle.Render(m.tr("  Clash/mihomo YAML, a base64 node list, or node links one per line"))
	}
	return m.listView(m.subs)
}

func localNodeID(id string) (string, bool) {
	name, ok := strings.CutPrefix(id, localRowPrefix)
	return name, ok
}

// nameFromPath suggests a subscription name for a file: its base name without
// the extension.
func nameFromPath(path string) string {
	base := filepath.Base(strings.Trim(path, `'"`))
	return strings.TrimSuffix(base, filepath.Ext(base))
}

// completePath completes the last element of a typed path like a shell does:
// to the only match, or to the longest common prefix of several. It returns
// the new value and the matching names; directories get a trailing slash and
// dotfiles only match an explicit "." prefix.
func completePath(input string) (string, []string) {
	if input == "~" {
		return "~/", nil
	}
	dir, prefix := filepath.Split(input)
	readDir := cmp.Or(dir, ".")
	if rest, ok := strings.CutPrefix(readDir, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			readDir = filepath.Join(home, rest)
		}
	}
	entries, err := os.ReadDir(readDir)
	if err != nil {
		return input, nil
	}
	var matches []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, prefix) || strings.HasPrefix(name, ".") && !strings.HasPrefix(prefix, ".") {
			continue
		}
		if info, err := os.Stat(filepath.Join(readDir, name)); err == nil && info.IsDir() {
			name += "/"
		}
		matches = append(matches, name)
	}
	if len(matches) == 0 {
		return input, nil
	}
	return dir + commonPrefix(matches), matches
}

func commonPrefix(values []string) string {
	prefix := values[0]
	for _, v := range values[1:] {
		for !strings.HasPrefix(v, prefix) {
			prefix = prefix[:len(prefix)-1]
		}
	}
	for !utf8.ValidString(prefix) { // don't split a multi-byte character
		prefix = prefix[:len(prefix)-1]
	}
	return prefix
}

// matchList renders completion candidates for the status line.
func matchList(matches []string) text {
	const shown = 8
	if len(matches) <= shown {
		return message("%s", strings.Join(matches, "  "))
	}
	return message("%s  … %d more", strings.Join(matches[:shown], "  "), len(matches)-shown)
}
