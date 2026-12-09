package subscription

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"mihomo-king/internal/config"
	"mihomo-king/internal/fileutil"
)

const versionFormat = "20060102T150405.000000000Z"

// History lists when prior configurations were archived, newest first.
func History(s *config.Settings, name string) ([]time.Time, error) {
	if _, err := findSavedSub(s, name); err != nil {
		return nil, err
	}
	files, err := os.ReadDir(s.SubHistoryDir(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var versions []time.Time
	// os.ReadDir sorts by name, and backup names sort by time.
	slices.Reverse(files)
	for _, file := range files {
		value, ok := strings.CutSuffix(file.Name(), ".yaml")
		if !ok || !file.Type().IsRegular() {
			continue
		}
		if at, err := time.Parse(versionFormat, value); err == nil {
			versions = append(versions, at)
		}
	}
	return versions, nil
}

// PrepareRollback compares an archived configuration with the current cache.
func PrepareRollback(s *config.Settings, name string, version time.Time) (*Change, error) {
	sub, err := findSavedSub(s, name)
	if err != nil {
		return nil, err
	}
	body, err := os.ReadFile(filepath.Join(s.SubHistoryDir(name), version.UTC().Format(versionFormat)+".yaml"))
	if err != nil {
		return nil, fmt.Errorf("read subscription version: %w", err)
	}
	res, err := Parse(body)
	if err != nil {
		return nil, fmt.Errorf("read subscription version: %w", err)
	}
	res.Body = body
	previous, err := readCache(s.SubPath(name))
	if err != nil {
		return nil, err
	}
	change, err := prepareChange(sub, previous, res)
	if err != nil {
		return nil, err
	}
	change.restore = true
	change.next.NoNodes = false
	return change, nil
}

func archiveCache(dir string, body []byte) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create subscription history: %w", err)
	}
	path := filepath.Join(dir, time.Now().UTC().Format(versionFormat)+".yaml")
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = os.ErrExist
		}
		return "", fmt.Errorf("archive subscription: %w", err)
	}
	if err := fileutil.WritePrivate(path, body); err != nil {
		return "", fmt.Errorf("archive subscription: %w", err)
	}
	return path, nil
}

func discardArchive(path string, err error) error {
	if path != "" {
		if removeErr := os.Remove(path); removeErr != nil {
			return errors.Join(err, fmt.Errorf("remove uncommitted subscription version: %w", removeErr))
		}
	}
	return err
}

// Delete removes a subscription, its cache, and its archived configurations.
func Delete(s *config.Settings, name string) error {
	expected, err := findSub(s, name)
	if err != nil {
		return err
	}
	lock, err := fileutil.LockDir(s.AppDir())
	if err != nil {
		return err
	}
	defer lock.Close()
	saved, err := s.ReadSaved()
	if err != nil {
		return err
	}
	sub, _ := saved.FindSub(name)
	if sub == nil || *sub != expected {
		return ErrStaleChange
	}
	path := s.SubPath(name)
	previous, err := readCache(path)
	if err != nil {
		return err
	}
	if previous != nil {
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	saved.RemoveSub(name)
	if err := saved.Save(); err != nil {
		if previous != nil {
			err = errors.Join(err, restoreCache(path, previous))
		}
		return err
	}
	s.Subscriptions = slices.Clone(s.Subscriptions)
	s.RemoveSub(name)
	if err := os.RemoveAll(s.SubHistoryDir(name)); err != nil {
		return fmt.Errorf("subscription deleted; remove subscription history: %w", err)
	}
	return nil
}
