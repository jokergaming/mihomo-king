package mihomo

import (
	"cmp"
	"errors"
	"fmt"
	"time"

	"mihomo-king/internal/api"
	"mihomo-king/internal/config"
)

// Reload rewrites the runtime config from the active subscription and applies
// it: mihomo reloads it over the API, sing-box is restarted. Nothing but the
// config file is touched when the tool is not running.
func Reload(s *config.Settings) error {
	if err := s.WriteActiveFromStore(); err != nil {
		return err
	}
	running, _ := Running(s)
	switch {
	case running && s.Tool() == config.ToolMihomo:
		if err := api.New(s.Controller, s.Secret).ReloadConfig(s.ConfigPath()); err != nil {
			return fmt.Errorf("reload: %w", err)
		}
	case running:
		if err := Restart(s); err != nil {
			return fmt.Errorf("restart: %w", err)
		}
	}
	return nil
}

// SetLANProxy persists the listener setting after applying it to a live core.
func SetLANProxy(s *config.Settings, enable bool) error {
	next := *s
	next.AllowLAN = new(enable)
	running, _ := Running(s)
	if running {
		if err := CheckActive(&next); err != nil {
			return err
		}
		if err := reloadLANProxy(&next); err != nil {
			return restoreLANProxy(s, err)
		}
	}
	if err := next.Save(); err != nil {
		err = fmt.Errorf("save LAN proxy setting: %w", err)
		if running {
			return restoreLANProxy(s, err)
		}
		return err
	}
	s.AllowLAN = next.AllowLAN
	return nil
}

func reloadLANProxy(s *config.Settings) error {
	if err := Reload(s); err != nil {
		return err
	}
	return waitPort(s.MixedPort, 5*time.Second)
}

func restoreLANProxy(s *config.Settings, err error) error {
	var restoreErr error
	if running, _ := Running(s); running {
		restoreErr = reloadLANProxy(s)
	} else {
		restoreErr = Start(s)
	}
	if restoreErr != nil {
		return errors.Join(err, fmt.Errorf("restore previous LAN proxy setting: %w", restoreErr))
	}
	return err
}

// SetChain validates and applies a chain before persisting it. If applying or
// saving fails, the previous runtime config is restored.
func SetChain(s *config.Settings, chain *config.ProxyChain) error {
	if chain != nil {
		if chain.Subscription != s.Active {
			return fmt.Errorf("chain subscription does not match the active subscription")
		}
		copy := *chain
		chain = &copy
	}
	previous := s.Chain
	if (previous == nil && chain == nil) || (previous != nil && chain != nil && *previous == *chain) {
		return nil
	}
	next := *s
	next.Chain = chain
	if err := CheckActive(&next); err != nil {
		return err
	}
	if err := Reload(&next); err != nil {
		return restoreChain(s, fmt.Errorf("apply chain: %w", err))
	}
	s.Chain = chain
	if err := s.Save(); err != nil {
		s.Chain = previous
		return restoreChain(s, fmt.Errorf("save chain: %w", err))
	}
	return nil
}

func restoreChain(s *config.Settings, err error) error {
	if restoreErr := Reload(s); restoreErr != nil {
		return fmt.Errorf("%w; restoring previous config also failed: %v", err, restoreErr)
	}
	return err
}

// SwitchSub applies subscription name as the runtime config. Its config is
// validated first, and if the runtime still rejects it the config of the
// currently active subscription is restored, so a broken subscription never
// replaces a working one. s is not modified: the caller records name as
// active (and saves) once this succeeds.
func SwitchSub(s *config.Settings, name string) error {
	sub, _ := s.FindSub(name)
	if sub == nil {
		return fmt.Errorf("no subscription named %q", name)
	}
	if sub.NoNodes {
		return fmt.Errorf("%s has no usable nodes; update it after selecting nodes in provider sharing settings", name)
	}
	next := *s
	next.Active = name
	if err := CheckActive(&next); err != nil {
		return fmt.Errorf("%s not activated: %w", name, err)
	}
	if err := Reload(&next); err != nil {
		err = fmt.Errorf("%s not activated: %w", name, err)
		if restoreErr := Reload(s); restoreErr != nil {
			err = fmt.Errorf("%w; restoring %s also failed: %v", err, cmp.Or(s.Active, "previous config"), restoreErr)
		}
		return err
	}
	return nil
}

// ApplyTun applies s.TunEnable without saving settings: the
// config file is rewritten, mihomo toggles TUN live, sing-box is restarted.
func ApplyTun(s *config.Settings) error {
	if s.TunEnable {
		if err := CheckTunPrivileges(s); err != nil {
			return err
		}
	}
	if err := s.WriteActiveFromStore(); err != nil {
		return err
	}
	running, _ := Running(s)
	switch {
	case running && s.Tool() == config.ToolMihomo:
		if err := api.New(s.Controller, s.Secret).SetTun(s.TunEnable); err != nil {
			return fmt.Errorf("tun live toggle: %w", err)
		}
	case running:
		if err := Restart(s); err != nil {
			return fmt.Errorf("restart for tun change: %w", err)
		}
	}
	if running {
		return verifyTun(s)
	}
	return nil
}

// ApplyMode applies s.Mode (already set and saved by the caller): mihomo
// switches live, sing-box is restarted with the rewritten config.
func ApplyMode(s *config.Settings) error {
	if err := s.WriteActiveFromStore(); err != nil {
		return err
	}
	running, _ := Running(s)
	switch {
	case running && s.Tool() == config.ToolMihomo:
		if err := api.New(s.Controller, s.Secret).SetMode(s.Mode); err != nil {
			return fmt.Errorf("mode live switch: %w", err)
		}
	case running:
		if err := Restart(s); err != nil {
			return fmt.Errorf("restart for mode change: %w", err)
		}
	}
	return nil
}
