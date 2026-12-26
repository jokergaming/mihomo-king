// Package tui implements the Bubble Tea terminal UI for mihomo-king.
package tui

import (
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"mihomo-king/internal/api"
	"mihomo-king/internal/config"
	"mihomo-king/internal/core"
)

type screen int

const (
	screenDashboard screen = iota
	screenSubs
	screenNodes
	screenSettings
)

// tunStage is the dashboard's modal flow for enabling TUN.
type tunStage int

const (
	tunIdle        tunStage = iota
	tunAskForeign           // another TUN is up: delete it / continue / cancel
	tunAskPassword          // sudo password needed (delete foreign TUN or setcap)
	tunAskCoreCaps          // sudo password for setcap after a core download
	tunAskInstalledCaps
)

// addForm is the input form open on the subscriptions screen, if any.
type addForm int

const (
	addNone addForm = iota
	addSub          // name, then url
	addNode         // node link
	addFile         // file path, then name
	addSubGroup
)

// Model is the root Bubble Tea model.
type Model struct {
	settings  *config.Settings
	screen    screen
	width     int
	height    int
	status    text // transient status / error line
	statusErr bool
	gPending  bool
	report    report

	// dashboard (live state)
	running               bool
	pid                   int
	version               string
	liveMode              string
	liveTun               bool
	capWarn               bool
	foreignTun            []string
	liveNodes             []dashboardNode
	nodeErr               error
	dashboardExpanded     bool
	dashboardOffset       int
	coreBusy              bool
	dashboardDelayEpoch   uint64
	dashboardDelays       map[string]dashboardDelayMsg
	dashboardDelayPending int
	dashboardDelayNext    time.Time
	traffic               dashboardTraffic
	favorites             favoritesView

	// tun enable flow (dashboard modal)
	tunStage   tunStage
	tunForeign []string // foreign TUN devices found when 't' was pressed
	tunDelDevs []string // devices the user chose to shut down (needs sudo)
	pwInput    textinput.Model

	// subscriptions
	subFolder       string
	movingSubs      map[string]bool
	checkedSubs     map[string]bool
	expandedSubs    map[string]bool
	sortSubs        bool
	subFocus        string
	subReturnFilter string
	moveFromFolder  string
	subs            list.Model
	addForm         addForm
	addStage        int // field of the open form being edited: 0 = first, 1 = second
	editingSub      bool
	editID          string
	editSource      string
	editLocal       bool
	editStage       int
	updatePrompt    string
	subBusy         bool
	subBatch        bool
	batch           *previewBatch
	subPreviews     []subPreview
	historyName     string
	historyList     list.Model
	nameInput       textinput.Model
	urlInput        textinput.Model // url, node link or file path

	// nodes
	groups         []api.Group
	nodes          list.Model
	curGroup       string // "" = group list shown; else members of this group
	pendingGroup   string
	pendingNode    string
	nodeDelays     map[string]int
	editingTestURL bool
	testURLInput   textinput.Model
	chainEntry     string
	nodeSwitchBusy bool

	// settings
	settingsList     list.Model
	settingsMenu     string
	editingSetting   bool
	settingKey       string
	settingInput     textinput.Model
	coreNotice       text
	coreUpdates      coreUpdateChecks
	settingsSaveBusy bool
	lanProxy         *lanProxyMsg
	pendingCore      coreDownload
	backups          []string
	pendingDeletion  *core.BackupDeletion
	autostartEnabled bool
	autostartLoaded  bool
	autostartBusy    bool
	languageBusy     bool
}

type coreDownload struct {
	tool    string
	channel string
}

// item is a generic list row. id holds the underlying name (title may be decorated).
type item struct {
	order int
	title string
	desc  string
	id    string
}

func (i item) Title() string       { return i.title }
func (i item) Description() string { return i.desc }
func (i item) FilterValue() string { return i.title }

// New builds the root model from loaded settings.
func New(s *config.Settings) Model {
	m := Model{settings: s}
	m.subs = newList("Subscriptions")
	m.nodes = newList("Nodes")
	m.settingsList = newList("Settings")

	m.nameInput = textinput.New()
	m.nameInput.Placeholder = "name (e.g. provider-a)"
	m.nameInput.CharLimit = 64
	m.urlInput = textinput.New()
	m.urlInput.Placeholder = "https://example.com/sub.yaml"
	m.urlInput.CharLimit = 2048
	m.testURLInput = textinput.New()
	m.testURLInput.Placeholder = "http://www.gstatic.com/generate_204"
	m.testURLInput.CharLimit = 2048
	m.settingInput = textinput.New()
	m.settingInput.CharLimit = 2048

	m.pwInput = textinput.New()
	m.pwInput.Placeholder = "sudo password"
	m.pwInput.EchoMode = textinput.EchoPassword
	m.pwInput.EchoCharacter = '•'
	m.pwInput.CharLimit = 128

	m.refreshLanguage()
	return m
}

func newList(title string) list.Model {
	l := list.New(nil, list.NewDefaultDelegate(), 0, 0)
	l.Title = title
	l.SetShowHelp(false)
	l.SetShowStatusBar(false)
	l.SetFilteringEnabled(true)
	return l
}

func (m Model) Init() tea.Cmd {
	if m.settings.CoreUpdateReminders {
		return tea.Batch(refreshStatusCmd(m.settings), tickCmd(), func() tea.Msg { return startCoreChecksMsg{} })
	}
	return tea.Batch(refreshStatusCmd(m.settings), tickCmd())
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		k := msg.String()
		if k != "g" {
			m.gPending = false
		}
		// Handled before any modal/filter so they always work.
		switch k {
		case "f2":
			if m.coreUpdates.notice.Latest != "" {
				m.coreUpdates.dismissed = m.coreUpdates.notice
				m.coreUpdates.notice = core.Update{}
				return m, nil
			}
		case "ctrl+c":
			m.stopBatch()
			return m, tea.Quit
		case "ctrl+l":
			return m.toggleLanguage()
		case "ctrl+z":
			return m, tea.Suspend
		}

	case tea.ResumeMsg: // back from ctrl+z: state may be stale
		return m.refreshDashboard()

	case list.FilterMatchesMsg:
		// A filter command can finish after a language change. Recompute from
		// current rows so its old item text cannot restore the previous language.
		if current := m.activeList(); current != nil && current.FilterState() != list.Unfiltered {
			restoreListState(current, *current)
		}
		return m, nil

	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		bodyH := msg.Height - 8
		if bodyH < 3 {
			bodyH = 3
		}
		m.subs.SetSize(m.subListSize())
		if m.historyName != "" {
			m.historyList.SetSize(m.subListSize())
		}
		m.nodes.SetSize(msg.Width-4, max(3, bodyH-2))
		if m.favorites.open {
			m.resizeFavorites()
		}
		m.resizeSettingsList()
		return m, nil

	case statusMsg:
		if m.running != msg.running || m.pid != msg.pid || !slices.EqualFunc(m.liveNodes, msg.nodes, func(a, b dashboardNode) bool {
			return a.target == b.target && a.proxyPort == b.proxyPort && a.String() == b.String()
		}) {
			m.clearDashboardDelays()
		}
		m.running, m.pid, m.version = msg.running, msg.pid, msg.version
		m.liveMode, m.liveTun, m.capWarn = msg.mode, msg.tun, msg.capWarn
		m.foreignTun = msg.foreignTun
		m.liveNodes, m.nodeErr = msg.nodes, msg.nodeErr
		cmd := tea.Batch(m.beginDashboardDelays(), m.syncTraffic())
		return m, cmd

	case trafficSample:
		cmd := m.receiveTraffic(msg)
		return m, cmd

	case trafficTick:
		if uint64(msg) == m.traffic.epoch && m.traffic.target.pid > 0 && m.screen == screenDashboard {
			return m, m.trafficCmd()
		}
		return m, nil

	case dashboardDelayMsg:
		if msg.epoch == m.dashboardDelayEpoch && m.dashboardDelays != nil && m.settings.DashboardLatencyEnabled {
			if pending, ok := m.dashboardDelays[msg.node]; !ok || pending.node != "" {
				return m, nil
			}
			m.dashboardDelays[msg.node] = msg
			m.dashboardDelayPending--
			if m.dashboardDelayPending == 0 && m.screen == screenDashboard {
				return m, dashboardDelayTickCmd(msg.epoch, time.Until(m.dashboardDelayNext))
			}
		}
		return m, nil

	case dashboardDelayTickMsg:
		if msg.epoch != m.dashboardDelayEpoch || m.dashboardDelayPending > 0 || m.screen != screenDashboard || !m.settings.DashboardLatencyEnabled || !m.running {
			return m, nil
		}
		return m.refreshDashboard()

	case startCoreChecksMsg:
		cmd := m.restartCoreChecks()
		return m, cmd

	case coreUpdateCheckedMsg:
		return m.finishCoreCheck(msg)

	case binaryCapsMsg:
		m.reloadSettings()
		return m.Update(coreActionMsg{msg.actionMsg})
	case binaryRenamedMsg:
		m.coreBusy = false
		if msg.err != nil {
			m.setError(msg.err)
			return m, nil
		}
		m.settings.SetChannelPath(msg.tool, msg.channel, msg.path)
		m.editingSetting = false
		m.settingInput.Blur()
		m.reloadSettings()
		m.setStatus("renamed binary to %s", msg.path)
		cmd := m.restartCoreChecks()
		return m, tea.Batch(refreshStatusCmd(m.settings), cmd)
	case lanProxyMsg:
		if m.settingsMenu == menuNetwork && !m.settingsSaveBusy && m.settings.LANProxyEnabled() {
			m.lanProxy = &msg
		}
		return m, nil
	case preferenceSavedMsg:
		m.settingsSaveBusy = false
		if msg.err != nil {
			m.setError(msg.err)
			if msg.key == settingLANProxy {
				return m, refreshStatusCmd(m.settings)
			}
			return m, nil
		}
		msg.apply(m.settings)
		if msg.key == subDisplayPreference {
			wasSorting := m.sortSubs
			m.sortSubs = false
			m.reloadSubs()
			if wasSorting {
				m.restoreSubFilter()
			}
			m.focusSub(m.subFocus)
			m.setStatus("view settings saved")
			return m, nil
		}
		if msg.key == subGroupPreference {
			if len(m.movingSubs) > 0 {
				m.revealSubFolder(m.subFolder)
				clear(m.checkedSubs)
				m.movingSubs = nil
			}
			m.addForm = addNone
			m.reloadSubs()
			m.setStatus("group saved")
			return m, nil
		}
		m.editingSetting = false
		m.settingInput.Blur()
		m.reloadSettings()
		m.setStatus("setting saved")
		switch msg.key {
		case settingLANProxy:
			m.lanProxy = nil
			m.clearDashboardDelays()
			if m.settings.LANProxyEnabled() {
				return m, tea.Batch(refreshStatusCmd(m.settings), refreshLANProxyCmd(m.settings))
			}
			return m, refreshStatusCmd(m.settings)
		case settingCoreInterval, settingCoreReminders, settingCoreSource, settingCoreChannel:
			cmd := m.restartCoreChecks()
			return m, cmd
		case settingCoreBackups, settingBackupRoot:
			return m, nil
		}
		m.clearDashboardDelays()
		return m, nil

	case tickMsg:
		if m.screen == screenSettings && m.settingsMenu == menuNetwork && !m.settingsSaveBusy && m.settings.LANProxyEnabled() {
			return m, tea.Batch(refreshStatusCmd(m.settings), tickCmd(), refreshLANProxyCmd(m.settings))
		}
		return m, tea.Batch(refreshStatusCmd(m.settings), tickCmd())

	case coreActionMsg:
		m.coreBusy = false
		return m.Update(msg.actionMsg)

	case backupsMsg:
		m.coreBusy = false
		if msg.err != nil {
			m.setError(msg.err)
			return m, nil
		}
		if len(msg.names) == 0 {
			m.setStatus("no backups for this channel")
			return m, nil
		}
		m.backups = msg.names
		m.editingSetting = true
		m.settingInput.SetValue(msg.names[0])
		m.settingInput.CursorEnd()
		return m, m.settingInput.Focus()

	case backupDeletionMsg:
		m.coreBusy = false
		if msg.err != nil {
			m.setError(msg.err)
			return m, nil
		}
		if len(msg.plan.Paths()) == 0 {
			m.setStatus("no core backup folders found")
			return m, nil
		}
		m.pendingDeletion = &msg.plan
		return m, nil
	case backupsDeletedMsg:
		m.coreBusy = false
		m.backups = nil
		if msg.err != nil {
			m.setError(msg.err)
		} else {
			m.setStatus("backup deletion complete")
		}
		return m, nil

	case languageSavedMsg:
		m.languageBusy = false
		if msg.err != nil {
			m.setErr("save language: %v", msg.err)
			return m, nil
		}
		m.settings.Language = msg.language
		m.refreshLanguage()
		m.setStatus("language saved")
		return m, nil

	case autostartMsg:
		m.autostartBusy = false
		m.autostartLoaded = msg.err == nil
		if msg.err != nil {
			m.setErr("autostart: %s", msg.err.Error())
		} else {
			m.autostartEnabled = msg.enabled
			if msg.changed {
				m.setStatus("autostart %s", message(autostartState(msg.enabled)))
			} else {
				m.setStatus("settings refreshed")
			}
		}
		m.reloadSettings()
		return m, nil

	case actionMsg:
		if msg.err != nil {
			m.coreNotice = text{}
			m.setError(msg.err)
		} else {
			m.setTextStatus(msg.note)
			if msg.notice {
				m.coreNotice = msg.note
			}
		}
		if m.screen == screenSubs {
			m.reloadSubs()
		}
		if msg.installedTool == m.settings.Tool() {
			cmd := m.restartCoreChecks()
			return m, tea.Batch(refreshStatusCmd(m.settings), cmd)
		}
		return m, refreshStatusCmd(m.settings)

	case subSwitchedMsg:
		if msg.err != nil {
			m.setError(msg.err)
		} else {
			m.settings.Active = msg.name
			if err := m.settings.Save(); err != nil {
				m.setError(err)
			} else {
				m.setStatus("switched to %s", msg.name)
			}
		}
		m.reloadSubs()
		return m, refreshStatusCmd(m.settings)

	case subOperationMsg:
		m.subBusy = false
		return m.Update(msg.result)

	case batchResult:
		return m.finishPreview(msg)
	case subPreview:
		return m.showSubPreview(msg)

	case subSavedMsg:
		return m.finishSubSave(msg)

	case subHistoryMsg:
		return m.showSubHistory(msg)

	case subDeletedMsg:
		if msg.err != nil {
			m.setErr("delete %s: %v", msg.name, subChangeError(msg.err))
		} else {
			m.setStatus("deleted %s", msg.name)
		}
		if msg.deleted {
			m.settings.RemoveSub(msg.name)
			delete(m.checkedSubs, msg.name)
		}
		m.reloadSubs()
		return m, nil

	case diagnosticsMsg:
		m.report.pending = text{}
		for _, check := range msg {
			m.report.lines = append(m.report.lines, message("[%s] %s: %s",
				message(string(check.Status)), message(check.Label), message(check.Detail, check.Args...)))
		}
		return m, nil

	case subDownloadedMsg:
		if msg.err != nil {
			m.setError(msg.err)
			return m, nil
		}
		if previous, _ := m.settings.FindSub(msg.sub.Name); previous != nil && msg.sub.NoNodes {
			msg.sub.NeedsUpdate = previous.NeedsUpdate
		}
		if !m.hasSubFolder(msg.sub.ViewGroup) {
			msg.sub.ViewGroup = ""
		}
		m.settings.UpsertSub(msg.sub)
		if err := m.settings.Save(); err != nil {
			m.setError(err)
		} else {
			m.setTextStatus(msg.note)
		}
		m.reloadSubs()
		return m, nil

	case subEditedMsg:
		m.reloadSubs()
		if msg.err != nil {
			m.setError(msg.err)
			return m, nil
		}
		if msg.sourceChanged {
			m.updatePrompt = msg.name
			m.setStatus("source saved; update now?")
		} else {
			m.setStatus("saved %s", msg.name)
		}
		return m, nil

	case pathCompletionMsg:
		completingAdd := m.addForm == addFile && m.addStage == 0
		completingEdit := m.editingSub && m.editStage == 1 && !m.editLocal && m.editSourceIsFile()
		if !completingAdd && !completingEdit || m.urlInput.Value() != msg.input {
			return m, nil // the user kept typing or left the form
		}
		m.urlInput.SetValue(msg.value)
		m.urlInput.CursorEnd()
		switch len(msg.matches) {
		case 0:
			m.setStatus("no matching files")
		case 1:
			m.setStatus("")
		default:
			m.setTextStatus(matchList(msg.matches))
		}
		return m, nil

	case groupsMsg:
		if msg.xrayNode != "" {
			m.settings.XrayNode = msg.xrayNode
		}
		if msg.err != nil {
			m.setErr("API: %s", errorText(msg.err))
			m.groups = nil
			m.pendingGroup = ""
			m.pendingNode = ""
		} else {
			m.groups = msg.groups
			if msg.note.key != "" {
				m.setTextStatus(msg.note)
			} else {
				m.setStatus("loaded proxy groups")
			}
		}
		m.openPendingGroupOrShowGroups()
		return m, nil

	case nodeSwitchMsg:
		m.nodeSwitchBusy = false
		return m.Update(msg.groupsMsg)

	case favoriteGroupsMsg:
		if m.favorites.open && msg.epoch == m.favorites.epoch {
			m.favorites.busy = false
			m.favorites.groups = msg.groups
			m.reloadFavorites()
			m.setStatus("")
			if msg.err != nil {
				m.setError(msg.err)
			}
		}
		return m, nil

	case favoriteSwitchMsg:
		m.favorites.busy = false
		if msg.err != nil {
			m.favorites.groups = msg.groups
			m.reloadFavorites()
			m.setError(msg.err)
			return m, nil
		}
		if msg.xrayNode != "" {
			m.settings.XrayNode = msg.xrayNode
		}
		m.favorites.open = false
		m.setTextStatus(msg.note)
		return m.refreshDashboard()

	case favoriteSavedMsg:
		m.settingsSaveBusy = false
		if msg.err != nil {
			m.setError(msg.err)
			return m, nil
		}
		m.settings.FavoriteNodes = msg.nodes
		if m.favorites.open {
			m.reloadFavorites()
		} else {
			previous := m.nodes
			m.showMembers(m.curGroup)
			restoreListState(&m.nodes, previous)
		}
		if msg.added {
			m.setStatus("favorite added")
		} else {
			m.setStatus("favorite removed")
		}
		return m, nil

	case chainMsg:
		if msg.err != nil {
			m.setError(msg.err)
			return m, nil
		}
		m.setTextStatus(msg.note)
		if !msg.running {
			return m, nil
		}
		m.pendingGroup = m.curGroup
		return m, loadGroupsCmd(m.settings, msg.note)

	case delayMsg:
		if msg.err != nil {
			m.setErr("delay: %s", msg.err.Error())
			return m, nil
		}
		m.applyDelayMsg(msg)
		if msg.node != "" {
			m.setStatus("%s: %d ms", msg.node, msg.delays[msg.node])
		} else {
			m.setStatus("tested %d nodes", len(msg.delays))
		}
		return m, nil
	}

	if m.report.title.key != "" {
		return m.updateReport(msg)
	}
	switch m.screen {
	case screenSubs:
		return m.updateSubs(msg)
	case screenNodes:
		return m.updateNodes(msg)
	case screenSettings:
		return m.updateSettings(msg)
	default:
		return m.updateDashboard(msg)
	}
}

// globalKey handles shared navigation after the active screen's input handlers.
func (m Model) globalKey(k string) (Model, tea.Cmd, bool) {
	switch k {
	case "g":
		if !m.gPending {
			m.gPending = true
			return m, nil, true
		}
		fallthrough
	case "gg", "G":
		m.gPending = false
		m.jumpToEdge(k == "G")
		return m, nil, true
	case "q":
		return m, tea.Quit, true
	case "tab":
		nm, cmd := m.switchScreen((m.screen + 1) % 4)
		return nm, cmd, true
	case "shift+tab":
		nm, cmd := m.switchScreen((m.screen + 3) % 4)
		return nm, cmd, true
	case "1":
		nm, cmd := m.switchScreen(screenDashboard)
		return nm, cmd, true
	case "2":
		nm, cmd := m.switchScreen(screenSubs)
		return nm, cmd, true
	case "3":
		nm, cmd := m.switchScreen(screenNodes)
		return nm, cmd, true
	case "4":
		nm, cmd := m.switchScreen(screenSettings)
		return nm, cmd, true
	}
	return m, nil, false
}

func (m *Model) activeList() *list.Model {
	switch m.screen {
	case screenSubs:
		return &m.subs
	case screenNodes:
		return &m.nodes
	case screenSettings:
		return &m.settingsList
	}
	return nil
}

func (m *Model) jumpToEdge(bottom bool) {
	if l := m.activeList(); l != nil {
		if bottom {
			l.GoToEnd()
		} else {
			l.GoToStart()
		}
		return
	}
	if bottom {
		v := m.dashboardViewport()
		v.GotoBottom()
		m.dashboardOffset = v.YOffset
	} else {
		m.dashboardOffset = 0
	}
}

// switchScreen activates a screen and kicks off its data refresh.
func (m Model) switchScreen(s screen) (Model, tea.Cmd) {
	if m.screen == screenDashboard && s != screenDashboard {
		m.dashboardExpanded = false
		m.clearDashboardDelays()
		m.resetTraffic()
	}
	m.screen = s
	m.gPending = false
	m.jumpToEdge(false)
	if s != screenNodes {
		m.chainEntry = ""
	}
	switch s {
	case screenSubs:
		m.reloadSubs()
		return m, nil
	case screenNodes:
		return m, loadGroupsCmd(m.settings)
	case screenSettings:
		if m.settingsMenu != "" {
			m.openSettingsMenu("")
		}
		return m.beginAutostart(false)
	default:
		return m.refreshDashboard()
	}
}

func (m Model) View() string {
	if m.report.title.key != "" {
		return m.withCoreUpdateNotice(m.reportViewport().View())
	}
	var page string
	switch m.screen {
	case screenSubs:
		page = m.viewScreen(m.viewSubs())
	case screenNodes:
		page = m.viewScreen(m.viewNodes())
	case screenSettings:
		page = m.viewScreen(m.viewSettings())
	default:
		if m.favorites.open {
			page = m.viewScreen(m.listView(m.favorites.list))
		} else {
			page = m.dashboardViewport().View()
		}
	}
	return m.withCoreUpdateNotice(page)
}

func (m Model) viewScreen(body string) string {
	return appStyle.Render(m.header() + "\n\n" + body + "\n\n" + m.footer())
}

func (m Model) header() string {
	tabs := []string{m.tr("1 Dashboard"), m.tr("2 Subscriptions"), m.tr("3 Nodes"), m.tr("4 Settings")}
	parts := make([]string, len(tabs))
	for i, t := range tabs {
		if int(m.screen) == i {
			parts[i] = activeTab.Render("[" + t + "]")
		} else {
			parts[i] = dimStyle.Render(" " + t + " ")
		}
	}
	return titleStyle.Render("mihomo-king") + "   " + strings.Join(parts, " ")
}

func (m Model) footer() string {
	var status string
	switch {
	case m.status.key == "":
	case m.statusErr:
		status = errStyle.Render("✗ " + m.render(m.status))
	default:
		status = okStyle.Render("• " + m.render(m.status))
	}
	return status + "\n" + dimStyle.Render(m.help())
}

func (m Model) help() string {
	return m.screenHelp() + " · " + m.tr("ctrl+l language")
}

func (m Model) screenHelp() string {
	switch m.screen {
	case screenSubs:
		switch {
		case m.historyName != "":
			return m.tr("↑/↓ choose · enter preview rollback · esc back")
		case m.sortSubs:
			return m.tr("↑/↓ choose · enter save · esc cancel")
		case len(m.movingSubs) > 0:
			return m.tr("enter open group · backspace up · v move here · esc cancel")
		case m.updatePrompt != "":
			return m.tr("y update now · n keep current · esc keep current")
		case m.editingSub && m.editStage == 1 && !m.editLocal && m.editSourceIsFile():
			return m.tr("tab complete path · enter save · esc cancel")
		case m.editingSub:
			return m.tr("enter next/save · esc cancel")
		case m.addForm == addFile && m.addStage == 0:
			return m.tr("tab complete path · enter next · esc cancel")
		case m.addForm != addNone:
			return m.tr("enter confirm · esc cancel")
		}
		if m.subs.FilterState() == list.Filtering {
			return m.tr("type to filter · enter apply · esc cancel")
		}
		help := m.tr("U preview selected") + " · " + m.tr("space select · ctrl+a all · m move · t view · s sort · K/J reorder · f new group · / filter")
		if m.subTree() {
			help += " · " + m.tr("←/→ collapse/expand")
		}
		return help + "\n" + m.tr("a add · i import · n node · e edit · u preview update · h history · d delete · enter open")
	case screenNodes:
		if m.editingTestURL {
			return m.tr("enter save url · esc cancel")
		}
		if m.nodes.FilterState() == list.Filtering {
			return m.tr("type to filter · enter apply · esc cancel")
		}
		if m.chainEntry != "" {
			return m.tr("c choose exit · x cancel chain setup · esc back · / filter")
		}
		help := m.tr("enter open/select · c set chain · x clear chain · l test · a test group · u set url · esc back · r reload · / filter · tab/1/2/3/4 switch · q quit")
		if group := m.findGroup(m.curGroup); group != nil && isSelectorType(group.Type) {
			help = m.tr("f toggle favorite") + " · " + help
		}
		return help
	case screenSettings:
		if m.pendingDeletion != nil {
			return m.tr("y delete · n/esc cancel")
		}
		if m.tunStage == tunAskCoreCaps || m.tunStage == tunAskInstalledCaps {
			return m.tr("enter confirm · esc cancel")
		}
		if m.editingSetting {
			if len(m.settingOptions(m.settingKey)) > 0 {
				return m.tr("tab complete · enter save · esc cancel")
			}
			return m.tr("enter save · esc cancel")
		}
		if m.settingsList.FilterState() == list.Filtering {
			return m.tr("type to filter · enter apply · esc cancel")
		}
		if m.settingsMenu == menuPaths {
			if runtime.GOOS == "linux" {
				return m.tr("enter set path · r rename · s grant permissions · esc back")
			}
			return m.tr("enter set path · r rename · esc back")
		}
		if m.settingsMenu == menuCore {
			return m.tr("enter open · esc back · / filter")
		}
		if m.settingsMenu == menuDownloads {
			return m.tr("enter choose channel · esc back · / filter")
		}
		if m.settingsMenu == "" {
			return m.tr("enter open · / filter · tab/1/2/3/4 switch · q quit")
		}
		return m.tr("enter edit/select · esc back · r refresh · / filter")
	default:
		if m.favorites.open {
			return m.tr("↑/↓ choose · enter switch · f remove favorite · esc back")
		}
		switch m.tunStage {
		case tunAskForeign:
			return m.tr("d shut down other tun (sudo) · c enable anyway · esc cancel")
		case tunAskPassword:
			return m.tr("enter confirm · esc cancel")
		}
		return m.tr("f favorites") + " · " + m.tr("d diagnose") + " · " + m.tr("s start · x stop · R restart · t toggle tun · r refresh · tab/2/3/4 switch · q quit")
	}
}

// filterOwnsKey reports whether the list's filter should consume this key:
// while typing a filter every key belongs to the list; once a filter is
// applied, esc clears it before any other esc behavior runs.
func filterOwnsKey(l list.Model, key string) bool {
	switch l.FilterState() {
	case list.Filtering:
		return true
	case list.FilterApplied:
		return key == "esc"
	}
	return false
}

func wrapListKey(l *list.Model, key string) bool {
	items := l.VisibleItems()
	if len(items) == 0 {
		return false
	}
	switch key {
	case "j", "down":
		if l.Index() >= len(items)-1 {
			l.Select(0)
			return true
		}
	case "k", "up":
		if l.Index() <= 0 {
			l.Select(len(items) - 1)
			return true
		}
	}
	return false
}

func (m *Model) setStatus(key string, args ...any) { m.setTextStatus(message(key, args...)) }
func (m *Model) setTextStatus(t text)              { m.status, m.statusErr = t, false }
func (m *Model) setErr(key string, args ...any)    { m.status, m.statusErr = message(key, args...), true }

var (
	appStyle   = lipgloss.NewStyle().Padding(1, 2)
	titleStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("63"))
	activeTab  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("213"))
	dimStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	labelStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	okStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
	errStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	warnStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
)
