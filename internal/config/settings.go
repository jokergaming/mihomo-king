// Package config manages mihomo-king's own settings and the generation of the
// mihomo runtime config.yaml from a subscription.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"gopkg.in/yaml.v3"

	"mihomo-king/internal/fileutil"
)

// Subscription is a stored subscription's metadata. Its YAML body lives on disk
// at <appdir>/subscriptions/<Name>.yaml. Updating re-downloads URL, or re-reads
// Path for a subscription imported from a local file.
type Subscription struct {
	ViewOrder   int    `yaml:"view_order,omitempty"`
	ViewGroup   string `yaml:"view_group,omitempty"`
	Name        string `yaml:"name"`
	URL         string `yaml:"url,omitempty"`
	Path        string `yaml:"path,omitempty"`
	UpdatedAt   string `yaml:"updated_at,omitempty"`
	UserInfo    string `yaml:"user_info,omitempty"` // raw subscription-userinfo header
	NoNodes     bool   `yaml:"no_nodes,omitempty"`
	NeedsUpdate bool   `yaml:"needs_update,omitempty"`
}

// LocalNode is a single node link pasted by the user. It is merged into the
// runtime config under the Local proxy group.
type LocalNode struct {
	ViewOrder int    `yaml:"view_order,omitempty"`
	ViewGroup string `yaml:"view_group,omitempty"`
	Name      string `yaml:"name"`
	Link      string `yaml:"link"`
}

// ProxyChain routes an exit node's connection through an entry node.
// Subscription scopes the chain so switching subscriptions cannot leave
// dangling node references in the active config.
type ProxyChain struct {
	Subscription string `yaml:"subscription"`
	Entry        string `yaml:"entry"`
	Exit         string `yaml:"exit"`
}

// Settings is the persisted application configuration.
type Settings struct {
	Language      string         `yaml:"-"` // UI preference stored separately from proxy settings
	ManagedTool   string         `yaml:"managed_tool"`
	MihomoBin     string         `yaml:"mihomo_bin"`
	MihomoDir     string         `yaml:"mihomo_dir"`
	SingBoxBin    string         `yaml:"sing_box_bin"`
	SingBoxDir    string         `yaml:"sing_box_dir"`
	XrayBin       string         `yaml:"xray_bin"`
	XrayDir       string         `yaml:"xray_dir"`
	XrayNode      string         `yaml:"xray_node,omitempty"`
	Controller    string         `yaml:"controller"`
	Secret        string         `yaml:"secret"`
	MixedPort     int            `yaml:"mixed_port"`
	AllowLAN      *bool          `yaml:"allow_lan,omitempty"`
	Mode          string         `yaml:"mode"`
	LogLevel      string         `yaml:"log_level"`
	TestURL       string         `yaml:"test_url"`
	TunEnable     bool           `yaml:"tun_enable"`
	TunDevice     string         `yaml:"tun_device"`
	TunAddress    string         `yaml:"tun_address"`
	Active        string         `yaml:"active"` // active subscription name
	Subscriptions []Subscription `yaml:"subscriptions"`
	LocalNodes    []LocalNode    `yaml:"local_nodes,omitempty"`
	Chain         *ProxyChain    `yaml:"chain,omitempty"`
	FavoriteNodes []FavoriteNode `yaml:"favorite_nodes,omitempty"`

	SubscriptionTree       bool           `yaml:"subscription_tree,omitempty"`
	SubscriptionSort       string         `yaml:"subscription_sort,omitempty"`
	SubscriptionGroupOrder map[string]int `yaml:"subscription_group_order,omitempty"`
	SubscriptionGroups     []string       `yaml:"subscription_groups,omitempty"`

	DashboardLatencyEnabled  bool              `yaml:"dashboard_latency_enabled"`
	DashboardLatencyInterval time.Duration     `yaml:"dashboard_latency_interval,omitempty"`
	CoreUpdateReminders      bool              `yaml:"core_update_reminders"`
	CoreUpdateInterval       string            `yaml:"core_update_interval,omitempty"`
	CoreBackupCount          int               `yaml:"core_backup_count"`
	CoreBackupRoot           string            `yaml:"core_backup_root,omitempty"`
	CoreChannels             map[string]string `yaml:"core_channels,omitempty"`
	AlphaBinaries            map[string]string `yaml:"alpha_binaries,omitempty"`
	CoreReleaseURLs          map[string]string `yaml:"core_release_urls,omitempty"`

	appDir string // resolved at Load; not persisted
}

const (
	ToolMihomo  = "mihomo"
	ToolSingBox = "sing-box"
	ToolXray    = "xray"
)

var ErrDashboardLatencyInterval = errors.New("dashboard latency interval must be at least 1s (e.g. 10s or 1m)")
var ErrCoreUpdateInterval = errors.New("enter an interval of at least 1s (e.g. 1d, 12h or 30m)")

func ParseCoreUpdateInterval(raw string) (time.Duration, error) {
	const day = 24 * time.Hour
	if days, ok := strings.CutSuffix(raw, "d"); ok {
		n, err := strconv.ParseInt(days, 10, 64)
		if err != nil || n <= 0 || n > math.MaxInt64/int64(day) {
			return 0, ErrCoreUpdateInterval
		}
		return time.Duration(n) * day, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < time.Second {
		return 0, ErrCoreUpdateInterval
	}
	return d, nil
}

func ValidateDashboardLatencyInterval(interval time.Duration) error {
	if interval < time.Second {
		return ErrDashboardLatencyInterval
	}
	return nil
}

// Load reads settings.yaml (creating it with defaults if absent), ensures the
// app directories and a secret exist, and persists any fill-ins.
func Load() (*Settings, error) {
	dir, err := appDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "subscriptions"), 0o755); err != nil {
		return nil, err
	}

	s := defaults()
	s.appDir = dir

	path := filepath.Join(dir, "settings.yaml")
	switch data, err := os.ReadFile(path); {
	case err == nil:
		if err := yaml.Unmarshal(data, s); err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		s.appDir = dir
	case os.IsNotExist(err):
		s.AllowLAN = new(false)
	default:
		return nil, err
	}

	s.applyDefaults()
	if err := s.resolveCorePaths(); err != nil {
		return nil, err
	}
	if err := ValidateDashboardLatencyInterval(s.DashboardLatencyInterval); err != nil {
		return nil, err
	}
	if _, err := ParseCoreUpdateInterval(s.CoreUpdateInterval); err != nil {
		return nil, err
	}
	s.ensureSecret()
	s.Language, err = s.LoadLanguage()
	if err != nil {
		return nil, err
	}
	if err := s.Save(); err != nil {
		return nil, err
	}
	return s, nil
}

// Save writes settings.yaml.
func (s *Settings) Save() error {
	data, err := yaml.Marshal(s)
	if err != nil {
		return err
	}
	return fileutil.WritePrivate(filepath.Join(s.appDir, "settings.yaml"), data)
}

// ReadSaved reads the persisted settings without applying defaults or writing back.
func (s *Settings) ReadSaved() (*Settings, error) {
	path := filepath.Join(s.appDir, "settings.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	saved := &Settings{appDir: s.appDir}
	if err := yaml.Unmarshal(data, saved); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return saved, nil
}

// Path helpers.
func (s *Settings) AppDir() string          { return s.appDir }
func (s *Settings) SubsDir() string         { return filepath.Join(s.appDir, "subscriptions") }
func (s *Settings) SubPath(n string) string { return filepath.Join(s.SubsDir(), n+".yaml") }
func (s *Settings) SubHistoryDir(n string) string {
	return filepath.Join(s.appDir, "subscription-history", n)
}
func (s *Settings) PidFile() string { return filepath.Join(s.appDir, s.Tool()+".pid") }
func (s *Settings) LogFile() string { return filepath.Join(s.appDir, s.Tool()+".log") }
func (s *Settings) ConfigPath() string {
	switch s.Tool() {
	case ToolSingBox:
		return filepath.Join(s.SingBoxDir, "config.json")
	case ToolXray:
		return filepath.Join(s.XrayDir, "config.json")
	default:
		return filepath.Join(s.MihomoDir, "config.yaml")
	}
}

func (s *Settings) Tool() string {
	switch s.ManagedTool {
	case ToolSingBox:
		return ToolSingBox
	case ToolXray:
		return ToolXray
	default:
		return ToolMihomo
	}
}

// LANProxyEnabled preserves the former per-core behavior for existing settings.
func (s *Settings) LANProxyEnabled() bool {
	if s.AllowLAN == nil {
		return s.Tool() == ToolMihomo
	}
	return *s.AllowLAN
}

func (s *Settings) mixedListenAddress() string {
	if s.LANProxyEnabled() {
		return "0.0.0.0"
	}
	return "127.0.0.1"
}

func (s *Settings) ToolLabel() string {
	switch s.Tool() {
	case ToolSingBox:
		return "sing-box"
	case ToolXray:
		return "xray"
	default:
		return "mihomo"
	}
}

func (s *Settings) Binary() string {
	return s.CoreBinary(s.Tool(), s.Channel(s.Tool()))
}

func (s *Settings) stableBinary(tool string) string {
	switch tool {
	case ToolSingBox:
		return s.SingBoxBin
	case ToolXray:
		return s.XrayBin
	default:
		return s.MihomoBin
	}
}

func (s *Settings) SetBinary(path string) {
	s.SetCoreBinary(s.Tool(), s.Channel(s.Tool()), path)
}

func (s *Settings) setStableBinary(tool, path string) {
	switch tool {
	case ToolSingBox:
		s.SingBoxBin = path
	case ToolXray:
		s.XrayBin = path
	default:
		s.MihomoBin = path
	}
}

func (s *Settings) RuntimeDir() string {
	switch s.Tool() {
	case ToolSingBox:
		return s.SingBoxDir
	case ToolXray:
		return s.XrayDir
	default:
		return s.MihomoDir
	}
}

// FindSub returns the subscription with the given name and its index, or (nil, -1).
func (s *Settings) FindSub(name string) (*Subscription, int) {
	for i := range s.Subscriptions {
		if s.Subscriptions[i].Name == name {
			return &s.Subscriptions[i], i
		}
	}
	return nil, -1
}

// UpsertSub inserts or replaces a subscription by name.
func (s *Settings) UpsertSub(sub Subscription) {
	if _, i := s.FindSub(sub.Name); i >= 0 {
		sub.ViewOrder = s.Subscriptions[i].ViewOrder
		sub.ViewGroup = s.Subscriptions[i].ViewGroup
		s.Subscriptions[i] = sub
		return
	}
	s.Subscriptions = append(s.Subscriptions, sub)
}

// RemoveSub deletes a subscription by name (and clears Active if it matched).
func (s *Settings) RemoveSub(name string) {
	if _, i := s.FindSub(name); i >= 0 {
		s.Subscriptions = append(s.Subscriptions[:i], s.Subscriptions[i+1:]...)
	}
	if s.Active == name {
		s.Active = ""
	}
	if s.Chain != nil && s.Chain.Subscription == name {
		s.Chain = nil
	}
	s.FavoriteNodes = slices.DeleteFunc(slices.Clone(s.FavoriteNodes), func(node FavoriteNode) bool {
		return node.Subscription == name
	})
}

// EditSub changes metadata while keeping the cached body and active selection.
func (s *Settings) EditSub(oldName, name, source string, isFile bool) (bool, error) {
	if err := ValidateSubName(name); err != nil {
		return false, err
	}
	if err := ValidateSubName(oldName); err != nil {
		return false, err
	}
	if strings.TrimSpace(source) == "" {
		return false, fmt.Errorf("source required")
	}
	sub, index := s.FindSub(oldName)
	if sub == nil {
		return false, fmt.Errorf("subscription %q no longer exists", oldName)
	}
	lock, err := fileutil.LockDir(s.AppDir())
	if err != nil {
		return false, err
	}
	defer lock.Close()
	if name != oldName {
		if other, _ := s.FindSub(name); other != nil {
			return false, fmt.Errorf("subscription %q already exists", name)
		}
	}
	old := *sub
	var oldChain *ProxyChain
	if s.Chain != nil {
		oldChain = new(ProxyChain)
		*oldChain = *s.Chain
	}
	changed := isFile != (old.Path != "") || isFile && source != old.Path || !isFile && source != old.URL
	updated := old
	updated.Name = name
	updated.URL, updated.Path = "", ""
	if isFile {
		updated.Path = source
	} else {
		updated.URL = source
	}
	updated.NeedsUpdate = old.NeedsUpdate || changed

	var moves []subPathMove
	if name != oldName {
		var err error
		moves, err = s.moveSubFiles(oldName, name)
		if err != nil {
			return false, err
		}
	}
	s.Subscriptions[index] = updated
	if s.Active == oldName {
		s.Active = name
	}
	if s.Chain != nil && s.Chain.Subscription == oldName {
		s.Chain.Subscription = name
	}
	favorites := s.FavoriteNodes
	if name != oldName {
		s.FavoriteNodes = slices.Clone(favorites)
		for i := range s.FavoriteNodes {
			if s.FavoriteNodes[i].Subscription == oldName {
				s.FavoriteNodes[i].Subscription = name
			}
		}
	}
	if err := s.Save(); err != nil {
		s.Subscriptions[index] = old
		s.Chain = oldChain
		s.FavoriteNodes = favorites
		if s.Active == name && oldName != name {
			s.Active = oldName
		}
		return false, undoSubMoves(moves, err)
	}
	return changed, nil
}

type subPathMove struct{ from, to string }

func (s *Settings) moveSubFiles(oldName, name string) ([]subPathMove, error) {
	var moved []subPathMove
	for _, move := range []subPathMove{
		{s.SubPath(oldName), s.SubPath(name)},
		{s.SubHistoryDir(oldName), s.SubHistoryDir(name)},
	} {
		if _, err := os.Lstat(move.to); err == nil {
			return nil, undoSubMoves(moved, fmt.Errorf("subscription destination already exists: %s", move.to))
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, undoSubMoves(moved, err)
		}
		if err := os.Rename(move.from, move.to); err == nil {
			moved = append(moved, move)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, undoSubMoves(moved, err)
		}
	}
	return moved, nil
}

func undoSubMoves(moved []subPathMove, err error) error {
	for _, move := range slices.Backward(moved) {
		if restoreErr := os.Rename(move.to, move.from); restoreErr != nil {
			err = errors.Join(err, fmt.Errorf("restore subscription files: %w", restoreErr))
		}
	}
	return err
}

func (s *Settings) FindLocalNode(name string) (*LocalNode, int) {
	for i := range s.LocalNodes {
		if s.LocalNodes[i].Name == name {
			return &s.LocalNodes[i], i
		}
	}
	return nil, -1
}

func (s *Settings) AddLocalNode(rawLink string) (LocalNode, error) {
	return s.AddLocalNodeInGroup(rawLink, "")
}

func (s *Settings) AddLocalNodeInGroup(rawLink, group string) (LocalNode, error) {
	proxy, err := ParseProxyLink(rawLink)
	if err != nil {
		return LocalNode{}, err
	}
	node := LocalNode{Name: str(proxy["name"]), Link: strings.TrimSpace(rawLink), ViewGroup: group}
	if node.Name == "" {
		return LocalNode{}, fmt.Errorf("node name required")
	}
	if _, i := s.FindLocalNode(node.Name); i >= 0 {
		node.ViewOrder = s.LocalNodes[i].ViewOrder
		node.ViewGroup = s.LocalNodes[i].ViewGroup
		s.LocalNodes[i] = node
	} else {
		s.LocalNodes = append(s.LocalNodes, node)
	}
	return node, nil
}

func (s *Settings) RemoveLocalNode(name string) bool {
	if _, i := s.FindLocalNode(name); i >= 0 {
		s.LocalNodes = append(s.LocalNodes[:i], s.LocalNodes[i+1:]...)
		if s.Chain != nil && (s.Chain.Entry == name || s.Chain.Exit == name) {
			s.Chain = nil
		}
		return true
	}
	return false
}

func (s *Settings) EditLocalNode(oldName, name, link string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("node name required")
	}
	if _, err := ParseProxyLink(link); err != nil {
		return err
	}
	_, index := s.FindLocalNode(oldName)
	if index < 0 {
		return fmt.Errorf("local node %q no longer exists", oldName)
	}
	if name != oldName {
		if other, _ := s.FindLocalNode(name); other != nil {
			return fmt.Errorf("local node %q already exists", name)
		}
	}
	old := s.LocalNodes[index]
	var oldChain *ProxyChain
	if s.Chain != nil {
		oldChain = new(ProxyChain)
		*oldChain = *s.Chain
	}
	s.LocalNodes[index] = LocalNode{Name: name, Link: link, ViewGroup: old.ViewGroup, ViewOrder: old.ViewOrder}
	if s.Chain != nil {
		if s.Chain.Entry == oldName {
			s.Chain.Entry = name
		}
		if s.Chain.Exit == oldName {
			s.Chain.Exit = name
		}
	}
	if err := s.Save(); err != nil {
		s.LocalNodes[index] = old
		s.Chain = oldChain
		return err
	}
	return nil
}

// ActiveYAML reads the active subscription's stored YAML body, or (nil, nil) if
// none is set.
func (s *Settings) ActiveYAML() ([]byte, error) {
	if s.Active == "" {
		return nil, nil
	}
	return os.ReadFile(s.SubPath(s.Active))
}

// ValidateSubName rejects names that would escape the subscriptions directory
// or create awkward hidden/control-character filenames.
func ValidateSubName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("name required")
	}
	if name == "." || name == ".." {
		return fmt.Errorf("subscription name cannot be %q", name)
	}
	if strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("subscription name cannot contain path separators")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return fmt.Errorf("subscription name cannot contain control characters")
		}
	}
	return nil
}

func defaults() *Settings {
	return &Settings{
		ManagedTool:              detectManagedTool(),
		MihomoBin:                findMihomoBin(),
		MihomoDir:                defaultMihomoDir(),
		SingBoxBin:               findSingBoxBin(),
		SingBoxDir:               defaultSingBoxDir(),
		XrayBin:                  findXrayBin(),
		XrayDir:                  defaultXrayDir(),
		Controller:               "127.0.0.1:9091", // not 9090: avoid colliding with a typical clash/meta controller
		TunDevice:                defaultTunDevice(),
		TunAddress:               "172.19.0.1/30",
		MixedPort:                7890,
		Mode:                     "rule",
		LogLevel:                 "info",
		TestURL:                  "http://www.gstatic.com/generate_204",
		DashboardLatencyEnabled:  true,
		DashboardLatencyInterval: 10 * time.Second,
		CoreUpdateInterval:       "1d",
		CoreBackupCount:          3,
	}
}

func (s *Settings) applyDefaults() {
	if s.ManagedTool == "" {
		s.ManagedTool = detectManagedTool()
	}
	if s.ManagedTool != ToolSingBox && s.ManagedTool != ToolXray {
		s.ManagedTool = ToolMihomo
	}
	if s.MihomoBin == "" {
		s.MihomoBin = findMihomoBin()
	}
	if s.MihomoDir == "" {
		s.MihomoDir = defaultMihomoDir()
	}
	if s.SingBoxBin == "" {
		s.SingBoxBin = findSingBoxBin()
	}
	if s.SingBoxDir == "" {
		s.SingBoxDir = defaultSingBoxDir()
	}
	if s.XrayBin == "" {
		s.XrayBin = findXrayBin()
	}
	if s.XrayDir == "" {
		s.XrayDir = defaultXrayDir()
	}
	if s.Controller == "" {
		s.Controller = "127.0.0.1:9091"
	}
	if s.TunDevice == "" {
		s.TunDevice = defaultTunDevice()
	}
	if s.TunAddress == "" {
		s.TunAddress = "172.19.0.1/30"
	}
	if s.MixedPort == 0 {
		s.MixedPort = 7890
	}
	if s.Mode == "" {
		s.Mode = "rule"
	}
	if s.LogLevel == "" {
		s.LogLevel = "info"
	}
	if s.TestURL == "" {
		s.TestURL = "http://www.gstatic.com/generate_204"
	}
	s.NormalizeForTool()
}

func (s *Settings) NormalizeForTool() {
	if !validOption(s.Mode, Modes(s.Tool())) {
		s.Mode = "rule"
	}
	if !validOption(s.LogLevel, LogLevels(s.Tool())) {
		s.LogLevel = "info"
	}
}

func Modes(tool string) []string {
	return []string{"rule", "global", "direct"}
}

func LogLevels(tool string) []string {
	if tool == ToolSingBox {
		return []string{"trace", "debug", "info", "warn", "error", "fatal", "panic"}
	}
	if tool == ToolXray {
		return []string{"debug", "info", "warning", "error", "none"}
	}
	return []string{"debug", "info", "warning", "error", "silent"}
}

func validOption(value string, options []string) bool {
	for _, option := range options {
		if value == option {
			return true
		}
	}
	return false
}

func (s *Settings) ensureSecret() {
	if s.Secret != "" {
		return
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		s.Secret = "mihomo-king"
		return
	}
	s.Secret = hex.EncodeToString(b)
}

func defaultMihomoDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "mihomo")
}

func defaultSingBoxDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "sing-box")
}

func defaultXrayDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "xray")
}

func appDir() (string, error) {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "mihomo-king"), nil
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
