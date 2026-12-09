package subscription

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mihomo-king/internal/config"
)

func TestRefreshRestoresCacheWhenSettingsSaveFails(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	s, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "nodes.txt")
	if err := os.WriteFile(src, []byte("trojan://password@node.example:443#new-node\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.Subscriptions = []config.Subscription{{Name: "sub", Path: src, NeedsUpdate: true}}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	cache := s.SubPath("sub")
	if err := os.WriteFile(cache, []byte("previous body"), 0o600); err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(s.AppDir(), "settings.yaml")
	// The destination is readable, but WritePrivate cannot create its longer temp name.
	longPath := filepath.Join(s.AppDir(), strings.Repeat("x", 255))
	if err := os.Rename(settingsPath, longPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(longPath, settingsPath); err != nil {
		t.Fatal(err)
	}

	if _, err := Refresh(s, "sub"); err == nil || !strings.Contains(err.Error(), "save subscription settings") {
		t.Fatalf("refresh error = %v", err)
	}
	body, err := os.ReadFile(cache)
	if err != nil || string(body) != "previous body" || !s.Subscriptions[0].NeedsUpdate {
		t.Fatalf("previous body and metadata lost: %q, %v, %+v", body, err, s.Subscriptions[0])
	}
}

func TestSubscriptionHistoryAcrossRefreshRenameAndRollback(t *testing.T) {
	s, source := historyFixture(t)
	name := "sub"
	cache := s.SubPath(name)
	original := readTestBody(t, cache)
	newBody := strings.ReplaceAll(string(original), "old.example", "new.example")
	writeTestBody(t, source, newBody)
	first, err := PrepareRefresh(s, name)
	if err != nil {
		t.Fatal(err)
	}
	stale, err := PrepareRefresh(s, name)
	if err != nil {
		t.Fatal(err)
	}
	writeTestBody(t, source, strings.ReplaceAll(newBody, "new.example", "later.example"))
	if !bytes.Equal(readTestBody(t, cache), original) {
		t.Fatal("preview changed cache")
	}
	diff := first.Diff()
	if !diff.Changed || len(diff.Sections) != 1 || !strings.Contains(strings.Join(diff.Sections[0].Changed, ","), "node") {
		t.Fatalf("changed endpoint not detected: %+v", diff)
	}
	if err := first.Save(s); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(readTestBody(t, cache), first.Result().Body) {
		t.Fatal("cache does not match preview")
	}
	if err := stale.Save(s); !errors.Is(err, ErrStaleChange) {
		t.Fatalf("stale preview save = %v", err)
	}
	if _, err := s.EditSub(name, "renamed", source, true); err != nil {
		t.Fatal(err)
	}
	name = "renamed"
	s, err = config.Load()
	if err != nil {
		t.Fatal(err)
	}
	versions, err := History(s, name)
	if err != nil || len(versions) != 1 {
		t.Fatalf("renamed history = %v, %v", versions, err)
	}
	rollback, err := PrepareRollback(s, name, versions[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := rollback.Save(s); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(readTestBody(t, s.SubPath(name)), original) {
		t.Fatal("rollback did not restore exact archived bytes")
	}
	versions, err = History(s, name)
	if err != nil || len(versions) != 2 {
		t.Fatalf("history after rollback = %v, %v", versions, err)
	}
	undo, err := PrepareRollback(s, name, versions[0])
	if err != nil || !bytes.Equal(undo.Result().Body, first.Result().Body) {
		t.Fatalf("rollback could not itself be undone: %v", err)
	}
	if sub, _ := s.FindSub(name); sub.Path != source || sub.ViewGroup != "group" || s.Active != name {
		t.Fatalf("rollback changed subscription metadata: %+v", sub)
	}
	dir := s.SubHistoryDir(name)
	info, err := os.Stat(filepath.Join(dir, versions[0].Format(versionFormat)+".yaml"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("history permissions: %v, %v", info, err)
	}
	if err := Delete(s, name); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted subscription history still exists: %v", err)
	}
}

func TestRefreshDoesNotArchiveFormattingOnlyChanges(t *testing.T) {
	s, source := historyFixture(t)
	original := readTestBody(t, source)
	writeTestBody(t, source, "# reformatted\n"+string(original))
	if _, err := Refresh(s, "sub"); err != nil {
		t.Fatal(err)
	}
	versions, err := History(s, "sub")
	if err != nil || len(versions) != 0 {
		t.Fatalf("history = %v, %v", versions, err)
	}
}

func historyFixture(t *testing.T) (*config.Settings, string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	s, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "source.yaml")
	const original = "proxies: [{name: node, type: socks5, server: old.example, port: 1080}]\nproxy-groups: [{name: PROXY, type: select, proxies: [node]}]\nrules: ['MATCH,PROXY']\n"
	writeTestBody(t, source, original)
	writeTestBody(t, s.SubPath("sub"), original)
	s.Subscriptions = []config.Subscription{{Name: "sub", Path: source, ViewGroup: "group"}}
	s.Active = "sub"
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	return s, source
}

func writeTestBody(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readTestBody(t *testing.T, path string) []byte {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return body
}
