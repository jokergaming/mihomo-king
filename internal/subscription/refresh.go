package subscription

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"mihomo-king/internal/config"
	"mihomo-king/internal/fileutil"
)

// Refresh re-reads a subscription's source and persists its cache and metadata.
func Refresh(s *config.Settings, name string) (*Result, error) {
	sub, index := s.FindSub(name)
	if sub == nil {
		return nil, fmt.Errorf("no such subscription")
	}
	if err := config.ValidateSubName(sub.Name); err != nil {
		return nil, err
	}
	var res *Result
	var err error
	if sub.Path != "" {
		res, err = ReadFile(sub.Path)
	} else {
		res, err = Download(sub.URL)
	}
	if err != nil {
		return nil, err
	}

	path := s.SubPath(name)
	var previous []byte
	var existed bool
	if !res.NoNodes {
		previous, err = os.ReadFile(path)
		existed = err == nil
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if err := Store(path, res); err != nil {
			return nil, err
		}
	}

	next := *s
	next.Subscriptions = slices.Clone(s.Subscriptions)
	updated := &next.Subscriptions[index]
	updated.UpdatedAt = time.Now().Format("2006-01-02 15:04")
	updated.NoNodes = res.NoNodes
	if !res.NoNodes {
		updated.NeedsUpdate = false
	}
	if sub.Path == "" {
		updated.UserInfo = res.UserInfo
	}
	if err := next.Save(); err != nil {
		err = fmt.Errorf("save subscription settings: %w", err)
		if !res.NoNodes {
			var restoreErr error
			if existed {
				restoreErr = fileutil.WritePrivate(path, previous)
			} else {
				restoreErr = os.Remove(path)
			}
			if restoreErr != nil {
				err = errors.Join(err, fmt.Errorf("restore cached subscription: %w", restoreErr))
			}
		}
		return nil, err
	}
	s.Subscriptions = next.Subscriptions
	return res, nil
}
