package tui

import (
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"mihomo-king/internal/api"
	"mihomo-king/internal/config"
)

type trafficTarget struct {
	tool, controller, secret string
	pid                      int
}

type dashboardTraffic struct {
	target trafficTarget
	epoch  uint64
	sample trafficSample
}

type trafficSample struct {
	epoch uint64
	value api.Traffic
	at    time.Time
	rates bool
	err   error
}

type trafficTick uint64

func (m *Model) resetTraffic() {
	m.traffic = dashboardTraffic{epoch: m.traffic.epoch + 1}
}

func (m *Model) syncTraffic() tea.Cmd {
	if m.screen != screenDashboard || !m.running || m.pid <= 0 || m.settings.Tool() == config.ToolXray {
		if m.traffic.target.pid != 0 {
			m.resetTraffic()
		}
		return nil
	}
	target := trafficTarget{m.settings.Tool(), m.settings.Controller, m.settings.Secret, m.pid}
	if m.traffic.target == target {
		return nil
	}
	m.resetTraffic()
	m.traffic.target = target
	return m.trafficCmd()
}

func (m Model) trafficCmd() tea.Cmd {
	target, epoch := m.traffic.target, m.traffic.epoch
	return func() tea.Msg {
		client := api.New(target.controller, target.secret)
		sample := trafficSample{epoch: epoch}
		switch target.tool {
		case config.ToolMihomo:
			sample.value, sample.err = client.Traffic()
			sample.rates = sample.err == nil
		case config.ToolSingBox:
			sample.value.Totals, sample.err = client.ConnectionTotals()
		}
		sample.at = time.Now()
		return sample
	}
}

func (m *Model) receiveTraffic(sample trafficSample) tea.Cmd {
	if sample.epoch != m.traffic.epoch || m.screen != screenDashboard || m.traffic.target.pid == 0 {
		return nil
	}
	previous := m.traffic.sample
	if m.traffic.target.tool == config.ToolSingBox && sample.err == nil && !previous.at.IsZero() && previous.err == nil {
		now, before := sample.value.Totals, previous.value.Totals
		if seconds := sample.at.Sub(previous.at).Seconds(); seconds > 0 && now.Upload >= before.Upload && now.Download >= before.Download {
			sample.value.Upload = uint64(float64(now.Upload-before.Upload) / seconds)
			sample.value.Download = uint64(float64(now.Download-before.Download) / seconds)
			sample.rates = true
		}
	}
	m.traffic.sample = sample
	if m.traffic.target.tool == config.ToolMihomo && sample.err == nil {
		// The next frame from /traffic arrives after a one-second interval.
		return m.trafficCmd()
	}
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return trafficTick(sample.epoch) })
}

func (m Model) trafficText() (speed, total string) {
	sample := m.traffic.sample
	switch {
	case !m.running:
		return dimStyle.Render(m.tr("(not running)")), ""
	case m.settings.Tool() == config.ToolXray:
		return m.tr("statistics unavailable for Xray"), ""
	case sample.err != nil:
		return m.tr("unavailable: %s", errorText(sample.err)), ""
	case sample.at.IsZero():
		return m.tr("reading traffic…"), ""
	}
	up, down := "—", "—"
	if sample.rates {
		up, down = trafficBytes(sample.value.Upload)+"/s", trafficBytes(sample.value.Download)+"/s"
	}
	return fmt.Sprintf("↑ %s  ↓ %s", up, down),
		fmt.Sprintf("↑ %s  ↓ %s", trafficBytes(sample.value.Totals.Upload), trafficBytes(sample.value.Totals.Download))
}

func trafficBytes(n uint64) string {
	const kib = 1024
	units := [...]string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	if n < kib {
		return fmt.Sprintf("%d B", n)
	}
	value, unit := float64(n)/kib, 0
	for value >= kib && unit < len(units)-1 {
		value /= kib
		unit++
	}
	return fmt.Sprintf("%.1f %s", value, units[unit])
}
