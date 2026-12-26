package tui

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"

	"mihomo-king/internal/config"
	"mihomo-king/internal/subscription"
)

type subOperationMsg struct{ result tea.Msg }

func (m Model) runSubOperation(cmd tea.Cmd) (tea.Model, tea.Cmd) {
	m.subBusy = true
	return m, func() tea.Msg { return subOperationMsg{result: cmd()} }
}

type subPreview struct {
	name   string
	change *subscription.Change
	err    error
}

type subSavedMsg struct {
	subs  []config.Subscription
	lines []text
	err   error
}

func (m Model) beginSubPreview(name, source string) (tea.Model, tea.Cmd) {
	if m.coreBusy {
		m.setStatus("core operation in progress…")
		return m, nil
	}
	m.report = report{
		title:   message("Subscription change preview · %s", name),
		pending: message("Reading subscription %s…", name),
	}
	settings := *m.settings
	return m.runSubOperation(func() tea.Msg {
		var change *subscription.Change
		var err error
		if source != "" {
			change, err = subscription.PrepareReplacement(&settings, name, source)
		} else {
			change, err = subscription.PrepareRefresh(&settings, name)
		}
		return subPreview{name: name, change: change, err: err}
	})
}

const previewConcurrency = 4

type previewBatch struct {
	ctx                context.Context
	cancel             context.CancelFunc
	results            []subPreview
	started, completed int
}
type batchResult struct {
	batch   *previewBatch
	index   int
	preview subPreview
}

func (m Model) beginBatchSubRefresh() (tea.Model, tea.Cmd) {
	if len(m.checkedSubs) == 0 {
		m.setErr("select subscriptions with Space before pressing U")
		return m, nil
	}
	var results []subPreview
	m.subBatch = true
	m.report = report{title: message("Batch subscription update")}
	for _, sub := range m.settings.Subscriptions {
		if m.checkedSubs[sub.Name] {
			results = append(results, subPreview{name: sub.Name})
		}
	}
	for _, node := range m.settings.LocalNodes {
		if m.checkedSubs[localRowPrefix+node.Name] {
			m.report.lines = append(m.report.lines, message("Skipped %s (individual local node)", node.Name))
		}
	}
	if len(results) == 0 {
		return m, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.batch = &previewBatch{ctx: ctx, cancel: cancel, results: results}
	m.subBusy = true
	return m.schedulePreviews()
}

func (m Model) schedulePreviews() (tea.Model, tea.Cmd) {
	b := m.batch
	m.report.pending = message("Reading subscriptions (%d/%d complete) · esc cancel", b.completed, len(b.results))
	var cmds []tea.Cmd
	for b.started < len(b.results) && b.started-b.completed < previewConcurrency {
		i := b.started
		b.started++
		name := b.results[i].name
		settings := *m.settings
		cmds = append(cmds, func() tea.Msg {
			change, err := subscription.PrepareRefreshContext(b.ctx, &settings, name)
			return batchResult{b, i, subPreview{name, change, err}}
		})
	}
	return m, tea.Batch(cmds...)
}

func (m Model) finishPreview(msg batchResult) (tea.Model, tea.Cmd) {
	b := m.batch
	if b != msg.batch {
		return m, nil
	}
	b.results[msg.index] = msg.preview
	b.completed++
	if b.completed < len(b.results) {
		return m.schedulePreviews()
	}
	m.stopBatch()
	for _, preview := range b.results {
		m.appendPreview(preview)
	}
	return m, nil
}

func (m *Model) stopBatch() {
	if m.batch == nil {
		return
	}
	m.batch.cancel()
	m.batch = nil
	m.subBusy = false
	m.report.pending = text{}
}

func (m Model) showSubPreview(preview subPreview) (tea.Model, tea.Cmd) {
	m.report.pending = text{}
	m.appendPreview(preview)
	return m, nil
}

func (m *Model) appendPreview(preview subPreview) {
	if preview.err != nil {
		m.report.lines = append(m.report.lines, message("Failed to preview %s (%s)", preview.name, subChangeError(preview.err)))
	} else {
		change := preview.change
		if m.subBatch {
			m.report.lines = append(m.report.lines, message("%s", preview.name))
		}
		if change.SourceChanged() {
			m.report.lines = append(m.report.lines, message("Subscription source changed."))
		}
		if change.Result().NoNodes {
			m.report.lines = append(m.report.lines, message("Provider returned no usable nodes. Saving retains the cached configuration."))
		} else {
			m.report.lines = append(m.report.lines, diffLines(change.Diff())...)
		}
		m.subPreviews = append(m.subPreviews, preview)
	}
	if len(m.subPreviews) > 0 {
		m.report.help = message("enter save to cache · esc cancel")
	}
}

func (m Model) saveSubPreviews() (tea.Model, tea.Cmd) {
	previews := m.subPreviews
	m.subPreviews = nil
	m.report.help = text{}
	m.report.pending = message("Saving subscription changes…")
	settings := *m.settings
	batch, restore := m.subBatch, m.historyName != ""
	return m.runSubOperation(func() tea.Msg {
		var result subSavedMsg
		for _, preview := range previews {
			name := preview.name
			if err := preview.change.Save(&settings); err != nil {
				if !batch {
					result.err = err
				}
				result.lines = append(result.lines, message("Failed to save %s (%s)", name, subChangeError(err)))
				continue
			}
			sub, _ := settings.FindSub(name)
			result.subs = append(result.subs, *sub)
			switch {
			case restore:
				result.lines = append(result.lines, message("Restored %s · Enter in subscriptions to apply", name))
			case sub.NoNodes && batch:
				result.lines = append(result.lines, message("Skipped %s (provider returned no usable nodes)", name))
			default:
				result.lines = append(result.lines, fetchedNote(message("updated %s", name), preview.change.Result()))
			}
		}
		return result
	})
}

func (m Model) finishSubSave(msg subSavedMsg) (tea.Model, tea.Cmd) {
	selected, _ := m.subs.SelectedItem().(item)
	for _, sub := range msg.subs {
		m.settings.UpsertSub(sub)
		if m.subBatch && !sub.NoNodes {
			delete(m.checkedSubs, sub.Name)
		}
	}
	m.reloadSubs()
	m.focusSub(selected.id)
	if !m.subBatch && msg.err == nil {
		m.report = report{}
		m.historyName = ""
		m.setTextStatus(msg.lines[0])
		return m, nil
	}
	m.report.pending = text{}
	m.report.offset = 0
	results := append([]text{message("Save results")}, msg.lines...)
	m.report.lines = append(results, m.report.lines...)
	return m, nil
}

func diffLines(diff subscription.Diff) []text {
	switch {
	case diff.Unreadable:
		return []text{message("The cached configuration could not be read for comparison.")}
	case !diff.Changed:
		return []text{message("Configuration content is unchanged.")}
	}
	var lines []text
	for _, section := range diff.Sections {
		label := message(section.Key)
		if section.Key == "rules" {
			lines = append(lines, message("Rules changed (%d → %d · +%d / −%d)", section.Before, section.After, section.RulesAdded, section.RulesRemoved))
			if section.Reordered {
				lines = append(lines, message("Order changed"))
			}
			continue
		}
		lines = append(lines, message("%s · +%d / −%d / ~%d", label, len(section.Added), len(section.Removed), len(section.Changed)))
		for _, entry := range []struct {
			sign  string
			names []string
		}{{"+", section.Added}, {"−", section.Removed}, {"~", section.Changed}} {
			if len(entry.names) > 0 {
				lines = append(lines, message("%s %s", entry.sign, previewNames(entry.names)))
			}
		}
		if section.Reordered {
			lines = append(lines, message("Order changed"))
		} else if len(section.Added)+len(section.Removed)+len(section.Changed) == 0 {
			lines = append(lines, message("Section contents changed"))
		}
	}
	if len(diff.Other) > 0 {
		lines = append(lines, message("Other configuration keys changed · %s", previewNames(diff.Other)))
	}
	return lines
}

func previewNames(names []string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, strings.Join(names, ", "))
}

type subHistoryMsg struct {
	name     string
	versions []time.Time
	err      error
}

func (m Model) openSubHistory(name string) (tea.Model, tea.Cmd) {
	if sub, _ := m.settings.FindSub(name); sub == nil {
		return m, nil
	}
	m.setStatus("Loading subscription history…")
	settings := *m.settings
	return m.runSubOperation(func() tea.Msg {
		versions, err := subscription.History(&settings, name)
		return subHistoryMsg{name: name, versions: versions, err: err}
	})
}

func (m Model) showSubHistory(msg subHistoryMsg) (tea.Model, tea.Cmd) {
	switch {
	case msg.err != nil:
		m.setError(msg.err)
	case len(msg.versions) == 0:
		m.setStatus("No saved versions for %s", msg.name)
	default:
		m.historyName = msg.name
		m.historyList = newList("")
		m.historyList.SetFilteringEnabled(false)
		m.historyList.SetSize(m.subListSize())
		rows := make([]list.Item, 0, len(msg.versions))
		for _, version := range msg.versions {
			rows = append(rows, item{id: version.Format(time.RFC3339Nano), title: version.Local().Format("2006-01-02 15:04:05.000")})
		}
		m.historyList.SetItems(rows)
		m.setStatus("")
	}
	return m, nil
}

func (m Model) updateSubHistory(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyMsg); ok {
		switch k.String() {
		case "esc", "backspace":
			m.historyName = ""
			return m, nil
		case "enter":
			if m.coreBusy {
				m.setStatus("core operation in progress…")
				return m, nil
			}
			row, ok := m.historyList.SelectedItem().(item)
			if !ok {
				return m, nil
			}
			version, err := time.Parse(time.RFC3339Nano, row.id)
			if err != nil {
				m.setError(err)
				return m, nil
			}
			name, settings := m.historyName, *m.settings
			m.report = report{
				title:   message("Rollback preview · %s · %s", name, row.title),
				pending: message("Reading subscription version…"),
			}
			return m.runSubOperation(func() tea.Msg {
				change, err := subscription.PrepareRollback(&settings, name, version)
				return subPreview{name: name, change: change, err: err}
			})
		}
	}
	var cmd tea.Cmd
	m.historyList, cmd = m.historyList.Update(msg)
	return m, cmd
}

func subChangeError(err error) text {
	if errors.Is(err, subscription.ErrStaleChange) {
		return message(subscription.ErrStaleChange.Error())
	}
	return errorText(err)
}
