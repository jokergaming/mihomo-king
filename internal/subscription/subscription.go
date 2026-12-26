// Package subscription downloads, imports and stores subscriptions. Every
// accepted format is normalized to Clash/mihomo YAML before it is stored.
package subscription

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"mihomo-king/internal/config"
	"mihomo-king/internal/fileutil"
)

// userAgent makes providers serve Clash-format YAML rather than a raw node list.
const userAgent = "clash.meta/1.19 (mihomo-king)"
const nodeListUserAgent = "v2rayN/6.0"
const maxBody = 32 << 20 // 32 MiB

var errNoProxies = errors.New("subscription has no proxies")
var errPlaceholderNodes = errors.New("subscription provider returned placeholder nodes")

var documentationNetworks = [...]netip.Prefix{
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("2001:db8::/32"),
}

// defaultGroup is the select group generated for subscriptions that carry
// nodes but no proxy groups (node lists, bare proxy lists).
const defaultGroup = "PROXY"

// reservedNames are proxy/group names mihomo or this tool already use; nodes
// converted from links are renamed rather than collide with them.
var reservedNames = []string{"DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE", "GLOBAL", defaultGroup, config.LocalGroupName}

// Result holds a fetched subscription, normalized to Clash/mihomo YAML.
type Result struct {
	Body         []byte
	UserInfo     string         // raw subscription-userinfo header, if any
	Proxies      int            // inline proxies in Body
	Skipped      map[string]int // node links that could not be converted, by scheme
	Fallback     bool           // the Clash response had no proxies; a node list was used
	Placeholders int            // links pointing to documentation addresses
	NoNodes      bool           // the provider currently has no usable nodes
}

// Download fetches a subscription URL in any format Parse accepts. Some
// providers serve an empty Clash config but a usable node list for v2rayN.
func Download(rawURL string) (*Result, error) {
	return download(context.Background(), rawURL)
}

func download(ctx context.Context, rawURL string) (*Result, error) {
	emptyResult, err := downloadWithUserAgent(ctx, rawURL, userAgent)
	if !errors.Is(err, errNoProxies) {
		return emptyResult, err
	}
	res, retryErr := downloadWithUserAgent(ctx, rawURL, nodeListUserAgent)
	if retryErr != nil {
		if errors.Is(retryErr, errNoProxies) || errors.Is(retryErr, errPlaceholderNodes) {
			emptyResult.NoNodes = true
			return emptyResult, nil
		}
		return nil, fmt.Errorf("Clash response has no proxies; alternate format: %w", retryErr)
	}
	res.Fallback = true
	return res, nil
}

// DownloadError carries only safe display values. Network errors may include
// credentials in nested redirect URLs, response status text or parse errors.
type DownloadError struct {
	Template string
	Args     []any
}

func (e *DownloadError) Error() string            { return fmt.Sprintf(e.Template, e.Args...) }
func downloadError(key string, args ...any) error { return &DownloadError{key, args} }

func requestError(host string, err error) error {
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if n, ok := errors.AsType[net.Error](err); ok && n.Timeout() {
		return downloadError("request to %s timed out (retry later)", host)
	}
	return downloadError("request to %s failed (check connectivity and TLS)", host)
}

func statusError(code int) error {
	switch {
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return downloadError("HTTP %d (check subscription credentials and expiry)", code)
	case code == http.StatusTooManyRequests:
		return downloadError("HTTP %d (rate limited, retry later)", code)
	case code >= 500 && code < 600:
		return downloadError("HTTP %d (provider error, retry later)", code)
	default:
		return downloadError("HTTP %d (check the subscription link)", code)
	}
}

func readBody(r io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, maxBody+1))
	if len(body) > maxBody {
		return nil, downloadError("subscription exceeds %d MiB", maxBody>>20)
	}
	return body, err
}

func downloadWithUserAgent(ctx context.Context, rawURL, agent string) (*Result, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil || req.URL.Hostname() == "" || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
		return nil, downloadError("invalid subscription URL (check the link)")
	}
	req.Header.Set("User-Agent", agent)
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, requestError(req.URL.Host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, statusError(resp.StatusCode)
	}
	body, err := readBody(resp.Body)
	if err != nil {
		if _, ok := err.(*DownloadError); ok {
			return nil, err
		}
		return nil, requestError(req.URL.Host, err)
	}
	res, err := Parse(body)
	if err != nil && !errors.Is(err, errNoProxies) && !errors.Is(err, errPlaceholderNodes) {
		return nil, downloadError("invalid subscription response (check format and link)")
	}
	if res != nil {
		res.UserInfo = resp.Header.Get("subscription-userinfo")
	}
	return res, err
}

// ReadFile imports a subscription file from disk in any format Parse accepts.
func ReadFile(path string) (*Result, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	body, err := readBody(f)
	if err != nil {
		return nil, err
	}
	return Parse(body)
}

// IsLocalPath reports whether a subscription source typed by the user names a
// file rather than a URL.
func IsLocalPath(source string) bool {
	source = unquote(source)
	for _, prefix := range []string{"/", "~", ".", "file://"} {
		if strings.HasPrefix(source, prefix) {
			return true
		}
	}
	return false
}

// ResolvePath turns a typed file source (~/x, file:///x, a relative path, a
// path quoted by terminal drag-and-drop) into an absolute path, so the file
// can be re-imported later from any working directory.
func ResolvePath(source string) (string, error) {
	path := unquote(source)
	if strings.HasPrefix(path, "file://") {
		u, err := url.Parse(path)
		if err != nil {
			return "", err
		}
		path = u.Path
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, path[1:])
	}
	if path == "" {
		return "", fmt.Errorf("file path required")
	}
	return filepath.Abs(path)
}

// unquote trims space and one pair of surrounding quotes.
func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '\'' || s[0] == '"') && s[len(s)-1] == s[0] {
		s = s[1 : len(s)-1]
	}
	return s
}

// Store leaves an existing usable body untouched when the provider has no nodes.
func Store(path string, res *Result) error {
	if res.NoNodes {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return fileutil.WritePrivate(path, res.Body)
}

// Parse normalizes a subscription body to Clash/mihomo YAML. It accepts a
// Clash/mihomo config, a base64-encoded node list (v2rayN style), or plain
// node links one per line. Node lists become proxies plus a PROXY select
// group routing everything; Clash configs are kept as they are.
func Parse(body []byte) (*Result, error) {
	text := strings.TrimSpace(strings.TrimPrefix(string(body), "\ufeff"))
	if text == "" {
		return nil, fmt.Errorf("subscription is empty")
	}
	if res, ok, err := parseClash(text); ok {
		return res, err
	}
	if decoded, ok := decodeBase64(text); ok {
		text = strings.TrimSpace(decoded)
		if res, ok, err := parseClash(text); ok {
			return res, err
		}
	}
	return parseLinks(text)
}

// parseClash handles a Clash/mihomo config. ok is false when text is not one,
// so the caller can try the node-list formats.
func parseClash(text string) (res *Result, ok bool, err error) {
	var root map[string]any
	if err := yaml.Unmarshal([]byte(text), &root); err != nil {
		if strings.Contains(text, "proxies:") || strings.Contains(text, "proxy-providers:") {
			return nil, true, fmt.Errorf("parse clash config: %w", err)
		}
		return nil, false, nil
	}
	_, hasProxies := root["proxies"]
	_, hasProviders := root["proxy-providers"]
	if !hasProxies && !hasProviders {
		return nil, false, nil
	}
	proxies, _ := root["proxies"].([]any)
	providers, _ := root["proxy-providers"].(map[string]any)
	if len(proxies) == 0 && len(providers) == 0 {
		return &Result{Body: []byte(text + "\n")}, true, errNoProxies
	}

	res = &Result{Body: []byte(text + "\n"), Proxies: len(proxies)}
	if groups, _ := root["proxy-groups"].([]any); len(groups) > 0 {
		return res, true, nil
	}
	// A bare proxy list (proxy-provider style) has nothing to select with.
	var names []string
	for _, proxy := range proxies {
		if m, ok := proxy.(map[string]any); ok {
			if name, _ := m["name"].(string); name != "" {
				names = append(names, name)
			}
		}
	}
	if len(names) == 0 {
		return res, true, nil
	}
	addDefaultGroup(root, names)
	if res.Body, err = yaml.Marshal(root); err != nil {
		return nil, true, err
	}
	return res, true, nil
}

// parseLinks converts node links, one per line, into a Clash config. Lines that
// are not links are ignored; links that cannot be converted are counted in
// Result.Skipped.
func parseLinks(text string) (*Result, error) {
	taken := map[string]bool{}
	for _, name := range reservedNames {
		taken[name] = true
	}
	var proxies []any
	var names []string
	skipped := map[string]int{}
	placeholders := 0
	var firstErr error
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		scheme, ok := linkScheme(line)
		if !ok {
			continue
		}
		proxy, err := config.ParseProxyLink(line)
		if err != nil {
			skipped[scheme]++
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		name, _ := proxy["name"].(string)
		server, _ := proxy["server"].(string)
		if isDocumentationAddress(server) {
			placeholders++
			continue
		}
		name = uniqueName(cmp.Or(strings.TrimSpace(name), scheme+"-"+server), taken)
		proxy["name"] = name
		proxies = append(proxies, proxy)
		names = append(names, name)
	}
	if len(proxies) == 0 {
		if placeholders > 0 {
			return nil, fmt.Errorf("%w: %d links use documentation IP addresses", errPlaceholderNodes, placeholders)
		}
		if firstErr != nil {
			return nil, fmt.Errorf("no supported node links: %w", firstErr)
		}
		return nil, fmt.Errorf("unrecognized subscription format (want Clash YAML, a base64 node list, or node links)")
	}

	root := map[string]any{"proxies": proxies}
	addDefaultGroup(root, names)
	body, err := yaml.Marshal(root)
	if err != nil {
		return nil, err
	}
	res := &Result{Body: body, Proxies: len(proxies), Placeholders: placeholders}
	if len(skipped) > 0 {
		res.Skipped = skipped
	}
	return res, nil
}

// addDefaultGroup gives a config without proxy groups a select group over all
// its proxies and, if it has no rules, routes everything through that group.
func addDefaultGroup(root map[string]any, names []string) {
	taken := map[string]bool{}
	for _, name := range names {
		taken[name] = true
	}
	group := uniqueName(defaultGroup, taken)
	root["proxy-groups"] = []any{map[string]any{"name": group, "type": "select", "proxies": names}}
	if rules, _ := root["rules"].([]any); len(rules) == 0 {
		root["rules"] = []string{"MATCH," + group}
	}
}

// uniqueName returns name, or name with a " 2", " 3"… suffix when it is taken,
// and marks the result taken. Providers often reuse node names; mihomo
// rejects duplicates.
func uniqueName(name string, taken map[string]bool) string {
	unique := name
	for i := 2; taken[unique]; i++ {
		unique = fmt.Sprintf("%s %d", name, i)
	}
	taken[unique] = true
	return unique
}

// linkScheme returns the lowercased scheme of a "scheme://…" line.
func linkScheme(line string) (string, bool) {
	scheme, _, ok := strings.Cut(line, "://")
	if !ok || scheme == "" {
		return "", false
	}
	for _, r := range scheme {
		if !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '+' || r == '-' || r == '.') {
			return "", false
		}
	}
	return strings.ToLower(scheme), true
}

func isDocumentationAddress(server string) bool {
	address, err := netip.ParseAddr(server)
	if err != nil {
		return false
	}
	for _, network := range documentationNetworks {
		if network.Contains(address.Unmap()) {
			return true
		}
	}
	return false
}

// decodeBase64 decodes a base64 subscription body. Providers differ in
// alphabet and padding, and some wrap the text across lines.
func decodeBase64(text string) (string, bool) {
	compact := strings.Join(strings.Fields(text), "")
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if decoded, err := enc.DecodeString(compact); err == nil && utf8.Valid(decoded) {
			return string(decoded), true
		}
	}
	return "", false
}

// Summary describes the result for a status line, e.g.
// "42 proxies · skipped 3 links (ssr)".
func (r *Result) Summary() string {
	return r.FormatSummary(fmt.Sprintf)
}

// FormatSummary shares subscription result presentation across interfaces.
func (r *Result) FormatSummary(format func(string, ...any) string) string {
	var parts []string
	if r.Proxies > 0 {
		key := "%d proxies"
		if r.Proxies == 1 {
			key = "%d proxy"
		}
		parts = append(parts, format(key, r.Proxies))
	}
	if len(r.Skipped) > 0 {
		total := 0
		for _, n := range r.Skipped {
			total += n
		}
		schemes := strings.Join(slices.Sorted(maps.Keys(r.Skipped)), ", ")
		key := "skipped %d links (%s)"
		if total == 1 {
			key = "skipped %d link (%s)"
		}
		parts = append(parts, format(key, total, schemes))
	}
	if r.Fallback {
		parts = append(parts, format("used node list (Clash response had no proxies)"))
	}
	if r.Placeholders > 0 {
		parts = append(parts, format("skipped %d placeholder nodes", r.Placeholders))
	}
	if r.NoNodes {
		parts = append(parts, format("no usable nodes (select nodes in provider sharing settings)"))
	}
	return strings.Join(parts, " · ")
}

// FormatUserInfo turns a raw subscription-userinfo header into a short human
// string like "12.3GiB / 100.0GiB, expires 2026-07-01". Returns "" if empty.
func FormatUserInfo(raw string) string {
	return FormatUserInfoWith(raw, fmt.Sprintf)
}

// FormatUserInfoWith allows interfaces to translate quota and expiry labels.
func FormatUserInfoWith(raw string, format func(string, ...any) string) string {
	if raw == "" {
		return ""
	}
	fields := map[string]int64{}
	for _, part := range strings.Split(raw, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		if n, err := strconv.ParseInt(strings.TrimSpace(kv[1]), 10, 64); err == nil {
			fields[strings.TrimSpace(kv[0])] = n
		}
	}

	var b strings.Builder
	used := fields["upload"] + fields["download"]
	switch {
	case fields["total"] > 0:
		fmt.Fprintf(&b, "%s / %s", humanBytes(used), humanBytes(fields["total"]))
	case used > 0:
		b.WriteString(format("used %s", humanBytes(used)))
	}
	if exp := fields["expire"]; exp > 0 {
		if b.Len() > 0 {
			b.WriteString(", ")
		}
		b.WriteString(format("expires %s", time.Unix(exp, 0).Format("2006-01-02")))
	}
	return b.String()
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%dB", n)
	}
	div, exp := int64(unit), 0
	for x := n / unit; x >= unit; x /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f%ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
