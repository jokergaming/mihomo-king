package mihomo

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"

	"mihomo-king/internal/api"
	"mihomo-king/internal/config"
)

type DiagnosticStatus string

const (
	DiagnosticOK      DiagnosticStatus = "OK"
	DiagnosticWarning DiagnosticStatus = "Warning"
	DiagnosticFailed  DiagnosticStatus = "Failed"
	DiagnosticInfo    DiagnosticStatus = "Info"
)

// Diagnostic keeps labels and message arguments available for TUI translation.
type Diagnostic struct {
	Label  string
	Status DiagnosticStatus
	Detail string
	Args   []any
}

func diagnostic(label string, status DiagnosticStatus, detail string, args ...any) Diagnostic {
	return Diagnostic{Label: label, Status: status, Detail: detail, Args: args}
}

// Diagnose probes the selected core and validates the configuration that would
// be applied on the next load. It does not start, stop, or reload the core.
func Diagnose(s *config.Settings) []Diagnostic {
	binaryPath, binaryErr := exec.LookPath(s.Binary())
	binary := diagnostic("binary", DiagnosticOK, "%s", safeDiagnosticText(binaryPath))
	if binaryErr != nil {
		binary = diagnostic("binary", DiagnosticFailed, "%s", safeDiagnosticText(binaryErr.Error()))
	}
	running, pid := trackedProcess(s)
	process := diagnostic("process", DiagnosticOK, "running (pid %d)", pid)
	if !running {
		process = diagnostic("process", DiagnosticWarning, "stopped")
		if pid > 0 {
			process = diagnostic("process", DiagnosticWarning, "tracked PID %d is stale or belongs to another executable", pid)
		}
	}
	checks := []Diagnostic{binary, process, diagnoseListener(s, running)}
	checks = append(checks, diagnoseTUN(s, running)...)

	cfg := diagnostic("stored configuration", DiagnosticOK, "validation passed")
	switch {
	case s.Active == "" && len(s.LocalNodes) == 0:
		cfg = diagnostic("stored configuration", DiagnosticWarning, "no active subscription or local node")
	case binaryErr != nil:
		cfg = diagnostic("stored configuration", DiagnosticWarning, "validation skipped because the core binary is unavailable")
	default:
		if err := CheckActive(s); err != nil {
			cfg = diagnostic("stored configuration", DiagnosticFailed, "%s", safeDiagnosticText(err.Error()))
		}
	}
	checks = append(checks, cfg)
	lines, hasErrors, err := recentCoreLog(s.LogFile())
	switch {
	case errors.Is(err, os.ErrNotExist), err == nil && lines == "":
		checks = append(checks, diagnostic("recent core log", DiagnosticInfo, "no log entries"))
	case err != nil:
		checks = append(checks, diagnostic("recent core log", DiagnosticWarning, "%s", safeDiagnosticText(err.Error())))
	case hasErrors:
		checks = append(checks, diagnostic("recent core errors", DiagnosticInfo, "%s", "\n"+lines))
	default:
		checks = append(checks, diagnostic("recent core log", DiagnosticInfo, "%s", "\n"+lines))
	}
	return checks
}

func diagnoseListener(s *config.Settings, running bool) Diagnostic {
	label, addr := "controller", controllerAddress(s.Controller)
	if s.Tool() == config.ToolXray {
		label, addr = "mixed port", fmt.Sprintf("127.0.0.1:%d", s.MixedPort)
	}
	if !running {
		if err := probeListener(addr); err != nil {
			return diagnostic(label, DiagnosticFailed, "%s", safeDiagnosticText(err.Error()))
		}
		return diagnostic(label, DiagnosticOK, "%s is available", addr)
	}
	if s.Tool() == config.ToolXray {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			return diagnostic(label, DiagnosticFailed, "%s", safeDiagnosticText(err.Error()))
		}
		_ = conn.Close()
	} else {
		if _, err := api.New(s.Controller, s.Secret).Configs(); err != nil {
			if errors.Is(err, api.ErrUnauthorized) {
				return diagnostic(label, DiagnosticFailed, "controller rejected the saved secret")
			}
			return diagnostic(label, DiagnosticFailed, "%s", safeDiagnosticText(err.Error()))
		}
	}
	return diagnostic(label, DiagnosticOK, "%s is reachable", addr)
}

func diagnoseTUN(s *config.Settings, running bool) []Diagnostic {
	if !s.TunEnable {
		return []Diagnostic{diagnostic("tun", DiagnosticInfo, "off in settings")}
	}
	checks := []Diagnostic{}
	if err := CheckTunPrivileges(s); err != nil {
		checks = append(checks, diagnostic("TUN permissions", DiagnosticFailed, "%s", safeDiagnosticText(err.Error())))
	} else if runtime.GOOS == "linux" && os.Geteuid() != 0 {
		hasCaps, inspected := HasNetCaps(s.Binary())
		switch {
		case !inspected:
			checks = append(checks, diagnostic("TUN permissions", DiagnosticWarning, "could not inspect core file capabilities"))
		case !hasCaps:
			checks = append(checks, diagnostic("TUN permissions", DiagnosticWarning, "core binary lacks cap_net_admin or cap_net_raw"))
		default:
			checks = append(checks, diagnostic("TUN permissions", DiagnosticOK, "core file capabilities are present"))
		}
	} else {
		checks = append(checks, diagnostic("TUN permissions", DiagnosticOK, "privilege check passed"))
	}
	if running {
		if TunDeviceUp(s.TunDevice) {
			checks = append(checks, diagnostic("tun", DiagnosticOK, "interface %s is up", s.TunDevice))
		} else {
			checks = append(checks, diagnostic("tun", DiagnosticFailed, "interface %s is missing or down", s.TunDevice))
		}
	}
	if devices := ForeignTunDevices(s.TunDevice); len(devices) > 0 {
		checks = append(checks, diagnostic("tun", DiagnosticWarning, "other TUN interfaces found: %s", strings.Join(devices, ", ")))
	}
	return checks
}

func recentCoreLog(path string) (string, bool, error) {
	const tailBytes = 16 << 10
	const tailLines = 8
	f, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", false, err
	}
	offset := max(0, info.Size()-tailBytes)
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return "", false, err
	}
	data, err := io.ReadAll(io.LimitReader(f, tailBytes))
	if err != nil {
		return "", false, err
	}
	log := safeDiagnosticText(string(data))
	if offset > 0 {
		if _, rest, ok := strings.Cut(log, "\n"); ok {
			log = rest
		}
	}
	log = strings.TrimSpace(log)
	var failures []string
	for line := range strings.SplitSeq(log, "\n") {
		for _, marker := range []string{"level=error ", "level=fatal ", "[Error]", "[Fatal]", "ERROR[", "FATAL[", "panic:"} {
			if strings.Contains(line, marker) {
				failures = append(failures, line)
				break
			}
		}
	}
	if len(failures) > 0 {
		return strings.Join(failures[max(0, len(failures)-tailLines):], "\n"), true, nil
	}
	lines := strings.Split(log, "\n")
	return strings.Join(lines[max(0, len(lines)-tailLines):], "\n"), false, nil
}

func safeDiagnosticText(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, ansi.Strip(value))
}
