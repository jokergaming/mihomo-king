package tui

import (
	tea "github.com/charmbracelet/bubbletea"

	"mihomo-king/internal/config"
	"mihomo-king/internal/subscription"
)

type subOperationMsg struct{ result tea.Msg }

func (m Model) runSubOperation(cmd tea.Cmd) (tea.Model, tea.Cmd) {
	m.subBusy = true
	return m, func() tea.Msg { return subOperationMsg{result: cmd()} }
}

type subRefreshedMsg struct {
	name string
	sub  config.Subscription
	note text
	err  error
}

func refreshSubCmd(settings config.Settings, name string) tea.Cmd {
	return func() tea.Msg {
		res, err := subscription.Refresh(&settings, name)
		if err != nil {
			return subRefreshedMsg{name: name, err: err}
		}
		sub, _ := settings.FindSub(name)
		note := fetchedNote(message("updated %s", name), res)
		return subRefreshedMsg{name: name, sub: *sub, note: note}
	}
}

func (m Model) beginBatchSubRefresh() (tea.Model, tea.Cmd) {
	if len(m.checkedSubs) == 0 {
		m.setErr("select subscriptions with Space before pressing U")
		return m, nil
	}
	m.report = report{title: message("Batch subscription update")}
	for _, sub := range m.settings.Subscriptions {
		if m.checkedSubs[sub.Name] {
			m.subUpdateQueue = append(m.subUpdateQueue, sub.Name)
		}
	}
	for _, node := range m.settings.LocalNodes {
		if m.checkedSubs[localRowPrefix+node.Name] {
			m.report.lines = append(m.report.lines, message("Skipped %s (individual local node)", node.Name))
		}
	}
	return m.nextBatchSubRefresh()
}

func (m Model) nextBatchSubRefresh() (tea.Model, tea.Cmd) {
	if len(m.subUpdateQueue) == 0 {
		m.report.pending = text{}
		m.report.offset = 0
		return m, nil
	}
	name := m.subUpdateQueue[0]
	m.report.pending = message("Updating %s (%d remaining)…", name, len(m.subUpdateQueue))
	return m, refreshSubCmd(*m.settings, name)
}

func (m Model) finishSubRefresh(msg subRefreshedMsg) (tea.Model, tea.Cmd) {
	batch := len(m.subUpdateQueue) > 0
	if msg.err == nil {
		selected, _ := m.subs.SelectedItem().(item)
		m.settings.UpsertSub(msg.sub)
		if batch && !msg.sub.NoNodes {
			delete(m.checkedSubs, msg.name)
		}
		m.reloadSubs()
		m.focusSub(selected.id)
	}
	if !batch {
		if msg.err != nil {
			m.setError(msg.err)
		} else {
			m.setTextStatus(msg.note)
		}
		return m, nil
	}
	line := msg.note
	switch {
	case msg.err != nil:
		line = message("Failed to update %s (%s)", msg.name, errorText(msg.err))
	case msg.sub.NoNodes:
		line = message("Skipped %s (provider returned no usable nodes)", msg.name)
	}
	m.report.lines = append(m.report.lines, line)
	m.subUpdateQueue = m.subUpdateQueue[1:]
	return m.nextBatchSubRefresh()
}
