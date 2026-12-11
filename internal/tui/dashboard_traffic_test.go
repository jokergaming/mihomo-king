package tui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mihomo-king/internal/api"
	"mihomo-king/internal/config"
)

func TestDashboardTrafficMihomoReadsFirstFrameWithTotals(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/traffic" || r.Header.Get("Authorization") != "Bearer test" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		fmt.Fprintln(w, `{"up":1024,"down":2048,"upTotal":4096,"downTotal":8192}`)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	m := Model{settings: &config.Settings{Controller: server.URL, Secret: "test"}, width: 80, height: 8}
	if got := m.View(); !strings.Contains(got, "traffic") || !strings.Contains(got, "(not running)") {
		t.Fatalf("stopped dashboard does not show traffic status:\n%s", got)
	}
	m, cmd := press(m, statusMsg{running: true, pid: 7, version: "test"})
	m, next := press(m, cmd())
	if got := m.View(); next == nil || !strings.Contains(got, "↑ 1.0 KiB/s  ↓ 2.0 KiB/s") || !strings.Contains(got, "↑ 4.0 KiB  ↓ 8.0 KiB") {
		t.Fatalf("first screen does not show live rates and totals:\n%s", got)
	}
	m, _ = press(m, statusMsg{running: true, pid: 8})
	m, _ = press(m, trafficSample{epoch: m.traffic.epoch - 1, at: time.Now(), rates: true})
	if !m.traffic.sample.at.IsZero() {
		t.Fatal("accepted sample from the previous core process")
	}
}

func TestDashboardTrafficSingBoxUsesElapsedTimeAndCounterResets(t *testing.T) {
	m := Model{settings: &config.Settings{ManagedTool: config.ToolSingBox}}
	m, _ = press(m, statusMsg{running: true, pid: 7})
	at := time.Now()
	sample := func(seconds int, upload, download uint64) trafficSample {
		return trafficSample{
			epoch: m.traffic.epoch,
			at:    at.Add(time.Duration(seconds) * time.Second),
			value: api.Traffic{Totals: api.TrafficTotals{Upload: upload, Download: download}},
		}
	}
	m, _ = press(m, sample(0, 4096, 8192))
	if m.traffic.sample.rates {
		t.Fatal("initial total is not an instantaneous rate")
	}
	m, _ = press(m, sample(2, 8192, 10240))
	if got := m.traffic.sample; !got.rates || got.value.Upload != 2048 || got.value.Download != 1024 {
		t.Fatalf("sample = %+v", got)
	}
	m, _ = press(m, sample(4, 50, 100))
	if m.traffic.sample.rates || m.traffic.sample.value.Totals.Upload != 50 {
		t.Fatal("counter reset produced a spurious rate")
	}
	epoch := m.traffic.epoch
	m, _ = m.switchScreen(screenNodes)
	if _, cmd := press(m, trafficTick(epoch)); cmd != nil {
		t.Fatal("traffic polling continued outside the dashboard")
	}
}
