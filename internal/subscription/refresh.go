package subscription

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"mihomo-king/internal/config"
	"mihomo-king/internal/fileutil"
)

var ErrStaleChange = errors.New("subscription changed; open a new preview")

// Change holds the exact candidate shown in a preview and the cache it was compared against.
type Change struct {
	before  config.Subscription
	next    config.Subscription
	cache   [sha256.Size]byte
	result  *Result
	diff    Diff
	restore bool
}

func (c *Change) Result() *Result { return c.result }
func (c *Change) Diff() Diff      { return c.diff }
func (c *Change) SourceChanged() bool {
	return c.next.URL != c.before.URL || c.next.Path != c.before.Path
}

// Refresh updates the cache directly for non-interactive callers.
func Refresh(s *config.Settings, name string) (*Result, error) {
	change, err := PrepareRefresh(s, name)
	if err != nil {
		return nil, err
	}
	if err := change.Save(s); err != nil {
		return nil, err
	}
	return change.result, nil
}

// PrepareRefresh reads the source and compares it with the cached configuration.
func PrepareRefresh(s *config.Settings, name string) (*Change, error) {
	return PrepareRefreshContext(context.Background(), s, name)
}

func PrepareRefreshContext(ctx context.Context, s *config.Settings, name string) (*Change, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sub, err := findSavedSub(s, name)
	if err != nil {
		return nil, err
	}
	return prepareRefresh(ctx, s, sub, sub.URL, sub.Path)
}

// PrepareReplacement previews re-importing an existing name from a different source.
func PrepareReplacement(s *config.Settings, name, source string) (*Change, error) {
	sub, err := findSavedSub(s, name)
	if err != nil {
		return nil, err
	}
	if IsLocalPath(source) {
		path, err := ResolvePath(source)
		if err != nil {
			return nil, err
		}
		return prepareRefresh(context.Background(), s, sub, "", path)
	}
	return prepareRefresh(context.Background(), s, sub, source, "")
}

func prepareRefresh(ctx context.Context, s *config.Settings, sub config.Subscription, url, path string) (*Change, error) {
	body, err := readCache(s.SubPath(sub.Name))
	if err != nil {
		return nil, err
	}
	var res *Result
	if path != "" {
		res, err = ReadFile(path)
	} else {
		res, err = download(ctx, url)
	}
	if err != nil {
		return nil, err
	}
	change, err := prepareChange(sub, body, res)
	if err != nil {
		return nil, err
	}
	change.next.URL, change.next.Path = url, path
	change.next.NoNodes = res.NoNodes
	change.next.NeedsUpdate = res.NoNodes && (sub.NeedsUpdate || sub.URL != url || sub.Path != path)
	if url != "" || sub.Path != path {
		change.next.UserInfo = res.UserInfo
	}
	return change, nil
}

func findSub(s *config.Settings, name string) (config.Subscription, error) {
	if err := config.ValidateSubName(name); err != nil {
		return config.Subscription{}, err
	}
	sub, _ := s.FindSub(name)
	if sub == nil {
		return config.Subscription{}, errors.New("no such subscription")
	}
	return *sub, nil
}

func findSavedSub(s *config.Settings, name string) (config.Subscription, error) {
	saved, err := s.ReadSaved()
	if err != nil {
		return config.Subscription{}, fmt.Errorf("read subscription settings: %w", err)
	}
	return findSub(saved, name)
}

func readCache(path string) ([]byte, error) {
	body, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return body, err
}

func cacheDigest(body []byte) [sha256.Size]byte {
	if body == nil {
		return [sha256.Size]byte{}
	}
	return sha256.Sum256(body)
}

func prepareChange(sub config.Subscription, body []byte, res *Result) (*Change, error) {
	c := &Change{before: sub, next: sub, cache: cacheDigest(body), result: res}
	if res.NoNodes {
		return c, nil
	}
	diff, err := compare(body, res.Body)
	if err != nil {
		return nil, err
	}
	c.diff = diff
	return c, nil
}

// Save archives the displaced cache and saves the candidate without re-reading its
// source. Settings and the cache must still match the preview.
func (c *Change) Save(s *config.Settings) error {
	lock, err := fileutil.LockDir(s.AppDir())
	if err != nil {
		return err
	}
	defer lock.Close()
	saved, err := s.ReadSaved()
	if err != nil {
		return fmt.Errorf("save subscription settings: %w", err)
	}
	sub, _ := saved.FindSub(c.before.Name)
	if sub == nil || *sub != c.before {
		return ErrStaleChange
	}
	path := s.SubPath(sub.Name)
	previous, err := readCache(path)
	if err != nil {
		return err
	}
	if cacheDigest(previous) != c.cache {
		return ErrStaleChange
	}
	next := c.next
	if !c.restore {
		next.UpdatedAt = time.Now().Format("2006-01-02 15:04")
	}
	replace := !c.result.NoNodes && !bytes.Equal(previous, c.result.Body)
	var archive string
	if replace && previous != nil && !c.diff.Unreadable && (c.restore || c.diff.Changed) {
		archive, err = archiveCache(s.SubHistoryDir(sub.Name), previous)
		if err != nil {
			return err
		}
	}
	if replace {
		if err := Store(path, c.result); err != nil {
			return discardArchive(archive, err)
		}
	}
	saved.UpsertSub(next)
	if err := saved.Save(); err != nil {
		err = fmt.Errorf("save subscription settings: %w", err)
		if replace {
			restoreErr := restoreCache(path, previous)
			if restoreErr != nil {
				return errors.Join(err, fmt.Errorf("restore cached subscription: %w", restoreErr))
			}
		}
		return discardArchive(archive, err)
	}
	s.Subscriptions = slices.Clone(s.Subscriptions)
	s.UpsertSub(next)
	return nil
}

func restoreCache(path string, body []byte) error {
	if body == nil {
		return os.Remove(path)
	}
	return fileutil.WritePrivate(path, body)
}
