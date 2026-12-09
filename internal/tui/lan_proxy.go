package tui

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strconv"

	tea "github.com/charmbracelet/bubbletea"

	"mihomo-king/internal/api"
	"mihomo-king/internal/config"
	"mihomo-king/internal/mihomo"
)

type lanProxyMsg struct {
	address netip.Addr
	port    int
	running bool
	err     error
}

func (m Model) toggleLANProxy() (Model, tea.Cmd) {
	s := *m.settings
	enable := !s.LANProxyEnabled()
	m.settingsSaveBusy = true
	m.setStatus("saving settings…")
	return m, func() tea.Msg {
		err := mihomo.SetLANProxy(&s, enable)
		return preferenceSavedMsg{
			key:   settingLANProxy,
			apply: func(settings *config.Settings) { settings.AllowLAN = s.AllowLAN },
			err:   err,
		}
	}
}

func refreshLANProxyCmd(settings *config.Settings) tea.Cmd {
	s := *settings
	return func() tea.Msg {
		address, err := lanIPv4(s.TunDevice)
		if err != nil || !address.IsValid() {
			return lanProxyMsg{err: err}
		}
		running, _ := mihomo.Running(&s)
		port := s.MixedPort
		if running {
			port, err = runtimeMixedPort(&s)
		}
		return lanProxyMsg{address: address, port: port, running: running, err: err}
	}
}

func lanIPv4(tunDevice string) (netip.Addr, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return netip.Addr{}, err
	}
	var address netip.Addr
	for _, iface := range interfaces {
		if iface.Name == tunDevice || iface.Flags&net.FlagUp == 0 ||
			iface.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			return netip.Addr{}, err
		}
		for _, raw := range addrs {
			prefix, err := netip.ParsePrefix(raw.String())
			ip := prefix.Addr()
			if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() {
				continue
			}
			if ip.IsPrivate() {
				return ip, nil
			}
			if !address.IsValid() {
				address = ip
			}
		}
	}
	return address, nil
}

func runtimeMixedPort(s *config.Settings) (int, error) {
	if s.Tool() == config.ToolMihomo {
		cfg, err := api.New(s.Controller, s.Secret).Configs()
		if err != nil {
			return 0, err
		}
		return cfg.Port, nil
	}
	data, err := os.ReadFile(s.ConfigPath())
	if err != nil {
		return 0, err
	}
	var cfg runtimeInbounds
	if err := json.Unmarshal(data, &cfg); err != nil {
		return 0, err
	}
	return cfg.mixedPort(), nil
}

type runtimeInbounds struct {
	Inbounds []struct {
		Tag        string `json:"tag"`
		Protocol   string `json:"protocol"`
		Port       int    `json:"port"`
		ListenPort int    `json:"listen_port"`
	} `json:"inbounds"`
}

func (c runtimeInbounds) mixedPort() int {
	for _, inbound := range c.Inbounds {
		if inbound.Tag == "mixed-in" || inbound.Protocol == "mixed" {
			return cmp.Or(inbound.ListenPort, inbound.Port)
		}
	}
	return 0
}

func (m Model) viewLANProxy() string {
	info := m.lanProxy
	switch {
	case m.settingsSaveBusy:
		return m.tr("saving settings…")
	case info == nil:
		return m.tr("Checking the LAN proxy address…")
	case info.err != nil:
		return m.tr("Cannot read the LAN proxy address: %v", info.err)
	case !info.address.IsValid():
		return m.tr("No active LAN IPv4 address found")
	case info.port <= 0 || info.port > 65535:
		return m.tr("The mixed proxy port is unavailable")
	}
	prompt := m.tr("Run on another device on the LAN")
	if !info.running {
		prompt = m.tr("Run on another device after starting the proxy")
	}
	endpoint := "http://" + net.JoinHostPort(info.address.String(), strconv.Itoa(info.port))
	command := fmt.Sprintf("export http_proxy=%s https_proxy=%s", endpoint, endpoint)
	if len(command) > m.width-4 {
		command = fmt.Sprintf("export http_proxy=%s &&\nexport https_proxy=%s", endpoint, endpoint)
	}
	return dimStyle.Render(prompt) + "\n" + command
}
