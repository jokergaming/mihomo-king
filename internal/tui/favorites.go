package tui

import (
	"slices"
	"strconv"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"

	"mihomo-king/internal/api"
	"mihomo-king/internal/config"
)

type favoritesView struct {
	list   list.Model
	open   bool
	busy   bool
	epoch  uint64
	groups []api.Group
	rows   []config.FavoriteNode
}

type favoriteGroupsMsg struct {
	epoch uint64
	groupsMsg
}

type favoriteSwitchMsg struct{ groupsMsg }

type favoriteSavedMsg struct {
	nodes []config.FavoriteNode
	added bool
	err   error
}

func (m Model) toggleFavorite(node config.FavoriteNode) (tea.Model, tea.Cmd) {
	settings := *m.settings
	m.settingsSaveBusy = true
	m.setStatus("saving settings…")
	return m, func() tea.Msg {
		added, err := settings.ToggleFavorite(node)
		return favoriteSavedMsg{nodes: settings.FavoriteNodes, added: added, err: err}
	}
}

func (m Model) toggleSelectedNodeFavorite() (tea.Model, tea.Cmd) {
	selected, ok := m.nodes.SelectedItem().(item)
	group := m.findGroup(m.curGroup)
	if !ok || group == nil || !isSelectorType(group.Type) || !slices.Contains(group.All, selected.id) {
		m.setErr("choose a node in a selector group to favorite")
		return m, nil
	}
	return m.toggleFavorite(config.FavoriteNode{Subscription: m.settings.Active, Group: group.Name, Node: selected.id})
}

func selectorMemberGroup(groups []api.Group, groupName, node string) *api.Group {
	for i := range groups {
		group := &groups[i]
		if group.Name == groupName && isSelectorType(group.Type) && slices.Contains(group.All, node) {
			return group
		}
	}
	return nil
}

func (m Model) openFavorites() (tea.Model, tea.Cmd) {
	m.favorites = favoritesView{open: true, busy: true, epoch: m.favorites.epoch + 1, list: newList("")}
	m.favorites.list.SetFilteringEnabled(false)
	m.resizeFavorites()
	m.reloadFavorites()
	if len(m.favorites.rows) == 0 {
		m.favorites.busy = false
		m.setStatus("press f on a node in a selector group to add it")
		return m, nil
	}
	m.setStatus("loading favorite nodes…")
	epoch := m.favorites.epoch
	settings := *m.settings
	return m, func() tea.Msg {
		return favoriteGroupsMsg{epoch: epoch, groupsMsg: loadGroups(&settings)}
	}
}

func (m *Model) resizeFavorites() {
	m.favorites.list.SetSize(max(1, m.width-4), max(3, m.height-8))
}

func (m *Model) reloadFavorites() {
	selected, _ := m.favorites.list.SelectedItem().(item)
	var rows []config.FavoriteNode
	var items []list.Item
	m.favorites.list.Title = m.tr("Favorite nodes")
	for _, favorite := range m.settings.FavoriteNodes {
		if favorite.Subscription != m.settings.Active {
			continue
		}
		title, desc := favorite.Node, favorite.Group
		if m.favorites.busy && m.favorites.groups == nil {
			desc += " · " + m.tr("checking availability…")
		} else if group := selectorMemberGroup(m.favorites.groups, favorite.Group, favorite.Node); group == nil {
			desc += " · " + m.tr("unavailable")
		} else if group.Now == favorite.Node {
			title = "● " + title
		}
		items = append(items, item{order: len(rows), id: strconv.Quote(favorite.Group) + strconv.Quote(favorite.Node), title: title, desc: desc})
		rows = append(rows, favorite)
	}
	m.favorites.rows = rows
	m.favorites.list.SetItems(items)
	for i, row := range items {
		if row.(item).id == selected.id {
			m.favorites.list.Select(i)
			break
		}
	}
}

func (m Model) updateFavorites(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyMsg); ok {
		if m.favorites.busy || m.settingsSaveBusy {
			return m, nil
		}
		switch key.String() {
		case "esc":
			m.favorites.open = false
			m.setStatus("")
			return m, nil
		case "enter", "f":
			selected, ok := m.favorites.list.SelectedItem().(item)
			if !ok {
				return m, nil
			}
			node := m.favorites.rows[selected.order]
			if key.String() == "f" {
				return m.toggleFavorite(node)
			}
			if m.coreBusy {
				m.setStatus("core operation in progress…")
				return m, nil
			}
			m.favorites.busy = true
			m.setStatus("switching…")
			return m, switchFavoriteCmd(*m.settings, node)
		}
	}
	var cmd tea.Cmd
	m.favorites.list, cmd = m.favorites.list.Update(msg)
	return m, cmd
}

func switchFavoriteCmd(settings config.Settings, node config.FavoriteNode) tea.Cmd {
	return func() tea.Msg {
		saved, err := settings.ReadSaved()
		if err != nil {
			return favoriteSwitchMsg{groupsMsg{err: err}}
		}
		if saved.Active != node.Subscription {
			return favoriteSwitchMsg{groupsMsg{err: config.ErrFavoriteSubscriptionChanged}}
		}
		snapshot := loadGroups(&settings)
		if snapshot.err != nil {
			return favoriteSwitchMsg{snapshot}
		}
		if selectorMemberGroup(snapshot.groups, node.Group, node.Node) == nil {
			snapshot.err = message("favorite node %s is unavailable in %s", node.Node, node.Group)
			return favoriteSwitchMsg{snapshot}
		}
		result := selectNodeAndLoadGroups(&settings, node.Group, node.Node)
		if result.err != nil {
			result.groups = snapshot.groups
		}
		return favoriteSwitchMsg{result}
	}
}
