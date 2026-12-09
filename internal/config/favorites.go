package config

import (
	"errors"
	"slices"

	"mihomo-king/internal/fileutil"
)

var ErrFavoriteSubscriptionChanged = errors.New("active subscription changed")

// FavoriteNode identifies a member of a selector in one subscription.
// An empty subscription identifies groups available with only local nodes.
type FavoriteNode struct {
	Subscription string `yaml:"subscription,omitempty"`
	Group        string `yaml:"group"`
	Node         string `yaml:"node"`
}

// ToggleFavorite saves the change before publishing it to the caller.
func (s *Settings) ToggleFavorite(favorite FavoriteNode) (bool, error) {
	lock, err := fileutil.LockDir(s.AppDir())
	if err != nil {
		return false, err
	}
	defer lock.Close()
	next, err := s.ReadSaved()
	if err != nil {
		return false, err
	}
	if favorite.Subscription != next.Active {
		return false, ErrFavoriteSubscriptionChanged
	}
	index := slices.Index(next.FavoriteNodes, favorite)
	if index < 0 {
		next.FavoriteNodes = append(next.FavoriteNodes, favorite)
	} else {
		next.FavoriteNodes = slices.Delete(next.FavoriteNodes, index, index+1)
	}
	if err := next.Save(); err != nil {
		return false, err
	}
	s.FavoriteNodes = next.FavoriteNodes
	return index < 0, nil
}
