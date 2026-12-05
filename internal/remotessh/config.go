package remotessh

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

const maxIncludeDepth = 16

var (
	// ErrInvalidHostInput indicates an empty or malformed host specification.
	ErrInvalidHostInput = errors.New("remotessh: invalid host input")
	// ErrHostExists indicates a Host alias already exists in the target SSH config file.
	ErrHostExists = errors.New("remotessh: host alias already exists")
	// ErrHostNotFound indicates a Host alias was not found in the target SSH config file.
	ErrHostNotFound = errors.New("remotessh: host alias not found")
	// ErrMultiPatternHost indicates the matching Host line defines multiple patterns
	// or wildcards and cannot be safely edited or removed automatically.
	ErrMultiPatternHost = errors.New("remotessh: host entry uses multiple patterns")
)

// AuthType selects the preferred SSH authentication strategy for a HostTarget.
type AuthType string

const (
	AuthAuto     AuthType = ""
	AuthKey      AuthType = "key"
	AuthPassword AuthType = "password"
)

// HostConfig describes a concrete SSH Host entry resolved from OpenSSH config files.
// It is a plain value type; mutate on a single goroutine.
type HostConfig struct {
	Alias        string
	HostName     string
	User         string
	Port         int
	IdentityFile string
	ProxyJump    string
	SourceFile   string
}

// EffectiveHostName returns HostName when set, otherwise Alias.
func (h HostConfig) EffectiveHostName() string {
	if h.HostName != "" {
		return h.HostName
	}
	return h.Alias
}

// EffectivePort returns Port when configured (>0), otherwise 22.
func (h HostConfig) EffectivePort() int {
	if h.Port > 0 {
		return h.Port
	}
	return 22
}

// HostTarget describes an ad-hoc connection target parsed from user input.
// It is a plain value type; mutate on a single goroutine.
type HostTarget struct {
	Host         string
	User         string
	Port         int
	IdentityFile string
	ProxyJump    string
	ConfigFile   string
	AuthType     AuthType
}

// Authority formats the target as a canonical SSH authority (e.g. "alice@10.0.0.5:2222",
// "[::1]:2222", or "dev-box").
func (t HostTarget) Authority() string {
	var b strings.Builder
	if t.User != "" {
		b.WriteString(t.User)
		b.WriteByte('@')
	}
	host := t.Host
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		b.WriteByte('[')
		b.WriteString(host)
		b.WriteByte(']')
	} else {
		b.WriteString(host)
	}
	if t.Port > 0 {
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(t.Port))
	}
	return b.String()
}

// ConfigOptions configures SSH config loading.
// It is a plain value type; mutate on a single goroutine.
type ConfigOptions struct {
	// ConfigFile overrides ~/.ssh/config when non-empty.
	ConfigFile string
	// HomeDir overrides os.UserHomeDir when non-empty (primarily for tests).
	HomeDir string
	// SSHDir overrides <HomeDir>/.ssh for relative Include resolution when non-empty.
	SSHDir string
}

// ParseSSHConfig reads ~/.ssh/config (or custom configFile when non-empty) and
// returns concrete HostConfig entries with inherited defaults applied according
// to OpenSSH first-match-wins rules.
// If configFile is empty and ~/.ssh/config does not exist, it returns nil, nil.
func ParseSSHConfig(configFile string) ([]HostConfig, error) {
	return ParseSSHConfigWithOptions(ConfigOptions{ConfigFile: configFile})
}

// ParseSSHConfigWithOptions parses an SSH config file using explicit path overrides.
func ParseSSHConfigWithOptions(opts ConfigOptions) ([]HostConfig, error) {
	homeDir := opts.HomeDir
	if homeDir == "" {
		var err error
		homeDir, err = os.UserHomeDir()
		if err != nil && opts.ConfigFile == "" {
			return nil, fmt.Errorf("remotessh: determine home directory: %w", err)
		}
	}
	sshDir := opts.SSHDir
	if sshDir == "" && homeDir != "" {
		sshDir = filepath.Join(homeDir, ".ssh")
	}

	custom := opts.ConfigFile != ""
	rootFile := expandTilde(opts.ConfigFile, homeDir)
	if rootFile == "" {
		if sshDir == "" {
			return nil, nil
		}
		rootFile = filepath.Join(sshDir, "config")
	}
	rootFile = filepath.Clean(rootFile)

	info, err := os.Stat(rootFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !custom {
			return nil, nil
		}
		return nil, fmt.Errorf("remotessh: stat ssh config %s: %w", rootFile, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("remotessh: ssh config %s is a directory", rootFile)
	}

	parser := sshConfigParser{
		homeDir:      homeDir,
		sshDir:       sshDir,
		rootDir:      filepath.Dir(rootFile),
		customConfig: custom,
		activeStack:  make(map[string]bool),
	}
	if err := parser.parseFile(rootFile, nil, 0); err != nil {
		return nil, err
	}
	return parser.resolve(), nil
}

type configCondition struct {
	patterns []string
	skip     bool // true for unsupported Match blocks (e.g. Match exec)
}

func (c configCondition) matches(alias string) bool {
	if c.skip {
		return false
	}
	if len(c.patterns) == 0 {
		return true
	}
	return matchHostPatterns(c.patterns, alias)
}

type configSection struct {
	conditions   []configCondition // all must match (enclosing Include conditions + own Host condition)
	sourceFile   string
	hostName     string
	user         string
	port         int
	identityFile string
	proxyJump    string
	proxyJumpSet bool
}

type aliasDecl struct {
	alias      string
	sourceFile string
}

type sshConfigParser struct {
	homeDir      string
	sshDir       string
	rootDir      string
	customConfig bool
	activeStack  map[string]bool

	sections  []configSection
	aliases   []aliasDecl
	seenAlias map[string]bool
}

func (p *sshConfigParser) parseFile(path string, inherited []configCondition, depth int) error {
	if depth > maxIncludeDepth {
		return nil
	}
	canon := canonicalPath(path)
	if p.activeStack[canon] {
		// Guard against Include cycles without failing the whole config.
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		if depth > 0 {
			// OpenSSH ignores missing/unreadable included files.
			return nil
		}
		return fmt.Errorf("remotessh: open ssh config %s: %w", path, err)
	}
	defer f.Close()

	p.activeStack[canon] = true
	defer delete(p.activeStack, canon)

	// Top-level directives before any Host/Match apply unconditionally (subject to inherited conditions).
	current := configSection{
		conditions: slices.Clone(inherited),
		sourceFile: path,
	}
	hasDirectives := false
	flush := func() {
		if hasDirectives {
			p.sections = append(p.sections, current)
			hasDirectives = false
		}
	}

	reader := bufio.NewReader(f)
	for {
		line, readErr := reader.ReadString('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return fmt.Errorf("remotessh: read ssh config %s: %w", path, readErr)
		}
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			keyword, rest := splitSSHDirective(trimmed)
			switch strings.ToLower(keyword) {
			case "host":
				flush()
				patterns := splitSSHArgs(rest)
				cond := configCondition{patterns: patterns}
				conds := append(slices.Clone(inherited), cond)
				current = configSection{
					conditions: conds,
					sourceFile: path,
				}
				// Register concrete aliases only when they satisfy any enclosing Include conditions.
				if !hasSkippedCondition(inherited) {
					for _, pat := range patterns {
						if isConcreteHostAlias(pat) && sectionMatches(inherited, pat) {
							p.recordAlias(pat, path)
						}
					}
				}
			case "match":
				flush()
				cond := parseMatchCondition(rest)
				conds := append(slices.Clone(inherited), cond)
				current = configSection{
					conditions: conds,
					sourceFile: path,
				}
			case "include":
				flush()
				// Keep current section's conditions active for both the Include and subsequent directives.
				includeConds := slices.Clone(current.conditions)
				for _, pattern := range splitSSHArgs(rest) {
					for _, target := range p.expandInclude(pattern) {
						if err := p.parseFile(target, includeConds, depth+1); err != nil {
							return err
						}
					}
				}
				// Reset directive fields for any directives following Include in the same Host block.
				current = configSection{
					conditions: includeConds,
					sourceFile: path,
				}
			case "hostname":
				if val := firstSSHArg(rest); val != "" && current.hostName == "" {
					current.hostName = val
					hasDirectives = true
				}
			case "user":
				if val := firstSSHArg(rest); val != "" && current.user == "" {
					current.user = val
					hasDirectives = true
				}
			case "port":
				if val := firstSSHArg(rest); val != "" && current.port == 0 {
					if port, err := parsePort(val); err == nil {
						current.port = port
						hasDirectives = true
					}
				}
			case "identityfile":
				if val := firstSSHArg(rest); val != "" && current.identityFile == "" {
					current.identityFile = val
					hasDirectives = true
				}
			case "proxyjump":
				if val := firstSSHArg(rest); val != "" && !current.proxyJumpSet {
					if !strings.EqualFold(val, "none") {
						current.proxyJump = val
					}
					current.proxyJumpSet = true
					hasDirectives = true
				}
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
	}
	flush()
	return nil
}

func (p *sshConfigParser) recordAlias(alias, sourceFile string) {
	if p.seenAlias == nil {
		p.seenAlias = make(map[string]bool)
	}
	if p.seenAlias[alias] {
		return
	}
	p.seenAlias[alias] = true
	p.aliases = append(p.aliases, aliasDecl{alias: alias, sourceFile: sourceFile})
}

func (p *sshConfigParser) expandInclude(pattern string) []string {
	expanded := expandTilde(pattern, p.homeDir)
	if expanded == "" {
		return nil
	}
	if filepath.IsAbs(expanded) {
		return globRegularFiles(expanded)
	}
	// OpenSSH resolves relative Include paths from ~/.ssh/.
	if p.sshDir != "" {
		if matches := globRegularFiles(filepath.Join(p.sshDir, expanded)); len(matches) > 0 {
			return matches
		}
	}
	// If a custom config file lives outside ~/.ssh and ~/.ssh had no matches,
	// also check relative to the custom config's directory.
	if p.customConfig && p.rootDir != "" && p.rootDir != p.sshDir {
		return globRegularFiles(filepath.Join(p.rootDir, expanded))
	}
	return nil
}

func (p *sshConfigParser) resolve() []HostConfig {
	if len(p.aliases) == 0 {
		return nil
	}
	out := make([]HostConfig, 0, len(p.aliases))
	for _, decl := range p.aliases {
		cfg := HostConfig{
			Alias:      decl.alias,
			SourceFile: decl.sourceFile,
		}
		proxyJumpSet := false
		for _, sec := range p.sections {
			if !sectionMatches(sec.conditions, decl.alias) {
				continue
			}
			// First-match-wins per OpenSSH ssh_config(5).
			if cfg.HostName == "" && sec.hostName != "" {
				cfg.HostName = expandHostNameTokens(sec.hostName, decl.alias)
			}
			if cfg.User == "" && sec.user != "" {
				cfg.User = sec.user
			}
			if cfg.Port == 0 && sec.port > 0 {
				cfg.Port = sec.port
			}
			if cfg.IdentityFile == "" && sec.identityFile != "" {
				cfg.IdentityFile = sec.identityFile
			}
			if !proxyJumpSet && sec.proxyJumpSet {
				cfg.ProxyJump = sec.proxyJump
				proxyJumpSet = true
			}
		}
		out = append(out, cfg)
	}
	return out
}

func sectionMatches(conds []configCondition, alias string) bool {
	for _, c := range conds {
		if !c.matches(alias) {
			return false
		}
	}
	return true
}

func hasSkippedCondition(conds []configCondition) bool {
	for _, c := range conds {
		if c.skip {
			return true
		}
	}
	return false
}

func parseMatchCondition(rest string) configCondition {
	args := splitSSHArgs(rest)
	if len(args) == 1 && strings.EqualFold(args[0], "all") {
		return configCondition{}
	}
	// Do not evaluate dynamic Match predicates (exec, user, originalhost, etc.).
	return configCondition{skip: true}
}

func isConcreteHostAlias(pat string) bool {
	if pat == "" || strings.HasPrefix(pat, "!") {
		return false
	}
	return !strings.ContainsAny(pat, "*?")
}

func matchHostPatterns(patterns []string, name string) bool {
	matchedPositive := false
	for _, pat := range patterns {
		if pat == "" {
			continue
		}
		if strings.HasPrefix(pat, "!") {
			if matchSSHPattern(pat[1:], name) {
				return false
			}
			continue
		}
		if matchSSHPattern(pat, name) {
			matchedPositive = true
		}
	}
	return matchedPositive
}

// matchSSHPattern implements OpenSSH wildcard matching where only '*' and '?'
// are special (no character classes or path separator barriers).
func matchSSHPattern(pattern, s string) bool {
	pi, si := 0, 0
	starIdx, matchIdx := -1, 0
	for si < len(s) {
		if pi < len(pattern) && (pattern[pi] == '?' || pattern[pi] == s[si]) {
			pi++
			si++
		} else if pi < len(pattern) && pattern[pi] == '*' {
			starIdx = pi
			matchIdx = si
			pi++
		} else if starIdx != -1 {
			pi = starIdx + 1
			matchIdx++
			si = matchIdx
		} else {
			return false
		}
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}

func splitSSHDirective(line string) (keyword, rest string) {
	i := 0
	for i < len(line) && line[i] != ' ' && line[i] != '\t' && line[i] != '=' {
		i++
	}
	keyword = line[:i]
	rest = line[i:]
	rest = strings.TrimLeft(rest, " \t")
	if strings.HasPrefix(rest, "=") {
		rest = strings.TrimLeft(rest[1:], " \t")
	}
	return keyword, strings.TrimSpace(rest)
}

func splitSSHArgs(s string) []string {
	var args []string
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			break
		}
		if s[i] == '"' {
			i++
			start := i
			for i < len(s) && s[i] != '"' {
				i++
			}
			args = append(args, s[start:i])
			if i < len(s) && s[i] == '"' {
				i++
			}
			continue
		}
		start := i
		for i < len(s) && s[i] != ' ' && s[i] != '\t' {
			i++
		}
		args = append(args, s[start:i])
	}
	return args
}

func firstSSHArg(s string) string {
	args := splitSSHArgs(s)
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

func expandHostNameTokens(value, alias string) string {
	if !strings.ContainsRune(value, '%') {
		return value
	}
	var b strings.Builder
	b.Grow(len(value))
	for i := 0; i < len(value); i++ {
		if value[i] == '%' && i+1 < len(value) {
			switch value[i+1] {
			case '%':
				b.WriteByte('%')
				i++
				continue
			case 'h', 'n':
				b.WriteString(alias)
				i++
				continue
			}
		}
		b.WriteByte(value[i])
	}
	return b.String()
}

func expandTilde(path, homeDir string) string {
	if path == "" || homeDir == "" {
		return path
	}
	if path == "~" {
		return homeDir
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		return filepath.Join(homeDir, path[2:])
	}
	return path
}

func globRegularFiles(pattern string) []string {
	matches, err := filepath.Glob(pattern)
	if err != nil || len(matches) == 0 {
		return nil
	}
	sort.Strings(matches)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		info, err := os.Stat(m)
		if err != nil || info.IsDir() {
			continue
		}
		out = append(out, m)
	}
	return out
}

func canonicalPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

func parsePort(raw string) (int, error) {
	port, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("%w: invalid port %q", ErrInvalidHostInput, raw)
	}
	return port, nil
}

// ParseHostInput parses user-entered SSH targets in any of these forms:
//   - "dev-box" (alias or hostname)
//   - "user@host"
//   - "user@host:2222" or "host:2222"
//   - "[::1]:2222" or "user@[::1]:2222" or "::1"
//   - "ssh user@host -p 2222" (supporting -p, -l, -i, -J, -F flags)
//   - "ssh://user@host:2222"
func ParseHostInput(raw string) (HostTarget, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || hasControlChars(trimmed) {
		return HostTarget{}, fmt.Errorf("%w: empty or control characters", ErrInvalidHostInput)
	}

	tokens, err := splitShellTokens(trimmed)
	if err != nil || len(tokens) == 0 {
		return HostTarget{}, fmt.Errorf("%w: malformed input", ErrInvalidHostInput)
	}

	var target HostTarget
	if strings.EqualFold(tokens[0], "ssh") {
		tokens = tokens[1:]
		if len(tokens) == 0 {
			return HostTarget{}, fmt.Errorf("%w: missing host after ssh", ErrInvalidHostInput)
		}
		var dest string
		for i := 0; i < len(tokens); i++ {
			tok := tokens[i]
			if tok == "--" {
				if i+1 < len(tokens) && dest == "" {
					dest = tokens[i+1]
					if i+2 < len(tokens) {
						return HostTarget{}, fmt.Errorf("%w: unexpected trailing arguments", ErrInvalidHostInput)
					}
					break
				}
				return HostTarget{}, fmt.Errorf("%w: missing host after --", ErrInvalidHostInput)
			}
			if strings.HasPrefix(tok, "-") && len(tok) >= 2 {
				flag := tok[:2]
				val := tok[2:]
				takeVal := func() (string, error) {
					if val != "" {
						return val, nil
					}
					if i+1 >= len(tokens) {
						return "", fmt.Errorf("%w: missing value for %s", ErrInvalidHostInput, flag)
					}
					i++
					return tokens[i], nil
				}
				switch flag {
				case "-p":
					v, err := takeVal()
					if err != nil {
						return HostTarget{}, err
					}
					port, err := parsePort(v)
					if err != nil {
						return HostTarget{}, err
					}
					target.Port = port
				case "-l":
					v, err := takeVal()
					if err != nil {
						return HostTarget{}, err
					}
					target.User = v
				case "-i":
					v, err := takeVal()
					if err != nil {
						return HostTarget{}, err
					}
					target.IdentityFile = v
				case "-J":
					v, err := takeVal()
					if err != nil {
						return HostTarget{}, err
					}
					target.ProxyJump = v
				case "-F":
					v, err := takeVal()
					if err != nil {
						return HostTarget{}, err
					}
					target.ConfigFile = v
				default:
					return HostTarget{}, fmt.Errorf("%w: unsupported ssh flag %q", ErrInvalidHostInput, tok)
				}
				continue
			}
			if dest != "" {
				return HostTarget{}, fmt.Errorf("%w: unexpected argument %q", ErrInvalidHostInput, tok)
			}
			dest = tok
		}
		if dest == "" {
			return HostTarget{}, fmt.Errorf("%w: missing host", ErrInvalidHostInput)
		}
		if err := parseHostDestination(dest, &target); err != nil {
			return HostTarget{}, err
		}
	} else {
		if len(tokens) != 1 {
			return HostTarget{}, fmt.Errorf("%w: unexpected whitespace in target", ErrInvalidHostInput)
		}
		if err := parseHostDestination(tokens[0], &target); err != nil {
			return HostTarget{}, err
		}
	}

	if err := validateHostTarget(target); err != nil {
		return HostTarget{}, err
	}
	return target, nil
}

func parseHostDestination(dest string, target *HostTarget) error {
	if strings.HasPrefix(strings.ToLower(dest), "ssh://") {
		dest = dest[len("ssh://"):]
		if idx := strings.IndexAny(dest, "/?#"); idx >= 0 {
			dest = dest[:idx]
		}
	}
	if dest == "" {
		return fmt.Errorf("%w: empty host", ErrInvalidHostInput)
	}

	hostPart := dest
	if at := strings.LastIndexByte(dest, '@'); at >= 0 {
		user := dest[:at]
		hostPart = dest[at+1:]
		if user == "" || hostPart == "" {
			return fmt.Errorf("%w: malformed user@host", ErrInvalidHostInput)
		}
		if target.User == "" {
			target.User = user
		}
	}

	if strings.HasPrefix(hostPart, "[") {
		closeIdx := strings.IndexByte(hostPart, ']')
		if closeIdx < 0 {
			return fmt.Errorf("%w: unclosed IPv6 bracket", ErrInvalidHostInput)
		}
		host := hostPart[1:closeIdx]
		rest := hostPart[closeIdx+1:]
		if host == "" {
			return fmt.Errorf("%w: empty bracketed host", ErrInvalidHostInput)
		}
		if rest != "" {
			if !strings.HasPrefix(rest, ":") {
				return fmt.Errorf("%w: invalid suffix after bracketed host", ErrInvalidHostInput)
			}
			port, err := parsePort(rest[1:])
			if err != nil {
				return err
			}
			if target.Port == 0 {
				target.Port = port
			}
		}
		target.Host = host
		return nil
	}

	// Distinguish bare IPv6 (e.g. "::1", "2001:db8::1") from host:port.
	colonCount := strings.Count(hostPart, ":")
	if colonCount == 1 {
		host, portStr, err := net.SplitHostPort(hostPart)
		if err != nil || host == "" {
			return fmt.Errorf("%w: malformed host:port", ErrInvalidHostInput)
		}
		port, err := parsePort(portStr)
		if err != nil {
			return err
		}
		target.Host = host
		if target.Port == 0 {
			target.Port = port
		}
		return nil
	}
	if colonCount > 1 {
		if net.ParseIP(hostPart) == nil {
			return fmt.Errorf("%w: invalid IPv6 address %q", ErrInvalidHostInput, hostPart)
		}
		target.Host = hostPart
		return nil
	}

	target.Host = hostPart
	return nil
}

func validateHostTarget(t HostTarget) error {
	if t.Host == "" || strings.HasPrefix(t.Host, "-") || hasControlChars(t.Host) || strings.ContainsAny(t.Host, " \t") {
		return fmt.Errorf("%w: invalid host %q", ErrInvalidHostInput, t.Host)
	}
	if t.User != "" && (strings.HasPrefix(t.User, "-") || hasControlChars(t.User) || strings.ContainsAny(t.User, " \t")) {
		return fmt.Errorf("%w: invalid user %q", ErrInvalidHostInput, t.User)
	}
	if t.Port < 0 || t.Port > 65535 {
		return fmt.Errorf("%w: invalid port %d", ErrInvalidHostInput, t.Port)
	}
	if t.ProxyJump != "" && (strings.HasPrefix(t.ProxyJump, "-") || hasControlChars(t.ProxyJump) || strings.ContainsAny(t.ProxyJump, " \t")) {
		return fmt.Errorf("%w: invalid ProxyJump %q", ErrInvalidHostInput, t.ProxyJump)
	}
	if t.IdentityFile != "" && hasControlChars(t.IdentityFile) {
		return fmt.Errorf("%w: invalid IdentityFile", ErrInvalidHostInput)
	}
	if t.ConfigFile != "" && hasControlChars(t.ConfigFile) {
		return fmt.Errorf("%w: invalid ConfigFile", ErrInvalidHostInput)
	}
	switch t.AuthType {
	case AuthAuto, AuthKey, AuthPassword:
	default:
		return fmt.Errorf("%w: invalid AuthType %q", ErrInvalidHostInput, t.AuthType)
	}
	return nil
}

func splitShellTokens(s string) ([]string, error) {
	var tokens []string
	var cur strings.Builder
	inToken := false
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
				continue
			}
			cur.WriteByte(c)
			continue
		}
		switch c {
		case ' ', '\t':
			if inToken {
				tokens = append(tokens, cur.String())
				cur.Reset()
				inToken = false
			}
		case '\'', '"':
			quote = c
			inToken = true
		default:
			cur.WriteByte(c)
			inToken = true
		}
	}
	if quote != 0 {
		return nil, errors.New("unclosed quote")
	}
	if inToken {
		tokens = append(tokens, cur.String())
	}
	return tokens, nil
}

func hasControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// AddHostConfig safely appends a new Host block to configFile (defaulting to
// ~/.ssh/config when empty). It validates all fields against directive injection,
// ensures ~/.ssh has 0700 permissions, rejects duplicate concrete aliases in the
// target file with ErrHostExists, and writes atomically.
func AddHostConfig(configFile string, entry HostConfig) error {
	if err := validateHostConfigEntry(entry); err != nil {
		return err
	}

	homeDir, err := os.UserHomeDir()
	if err != nil && configFile == "" {
		return fmt.Errorf("remotessh: determine home directory: %w", err)
	}
	targetPath := expandTilde(configFile, homeDir)
	if targetPath == "" {
		targetPath = filepath.Join(homeDir, ".ssh", "config")
	}
	targetPath = filepath.Clean(targetPath)

	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("remotessh: create ssh config directory: %w", err)
	}

	var existing []byte
	fileMode := os.FileMode(0o600)
	if info, err := os.Stat(targetPath); err == nil {
		if info.IsDir() {
			return fmt.Errorf("remotessh: ssh config %s is a directory", targetPath)
		}
		fileMode = info.Mode().Perm()
		existing, err = os.ReadFile(targetPath)
		if err != nil {
			return fmt.Errorf("remotessh: read ssh config %s: %w", targetPath, err)
		}
		// Reject duplicate concrete alias in the target file (first-match-wins would shadow the append).
		parsed, err := ParseSSHConfigWithOptions(ConfigOptions{
			ConfigFile: targetPath,
			HomeDir:    homeDir,
		})
		if err == nil {
			for _, h := range parsed {
				if h.Alias == entry.Alias && canonicalPath(h.SourceFile) == canonicalPath(targetPath) {
					return fmt.Errorf("%w: %s", ErrHostExists, entry.Alias)
				}
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remotessh: stat ssh config %s: %w", targetPath, err)
	}

	block := formatHostConfigBlock(entry)
	var out strings.Builder
	out.Grow(len(existing) + len(block) + 2)
	out.Write(existing)
	if len(existing) > 0 {
		if existing[len(existing)-1] != '\n' {
			out.WriteByte('\n')
		}
		out.WriteByte('\n')
	}
	out.WriteString(block)
	return writeSSHConfigAtomic(targetPath, fileMode, []byte(out.String()))
}

// UpdateHostConfig updates an existing single-alias Host block named oldAlias
// in configFile (defaulting to ~/.ssh/config) while preserving all other blocks
// and comments. It returns ErrHostNotFound if oldAlias is absent, ErrHostExists
// if renaming collides with another alias in the same file, and
// ErrMultiPatternHost if the matching Host line contains multiple patterns.
func UpdateHostConfig(configFile, oldAlias string, entry HostConfig) error {
	if !isConcreteHostAlias(oldAlias) || strings.HasPrefix(oldAlias, "-") || hasControlChars(oldAlias) || strings.ContainsAny(oldAlias, " \t\"") {
		return fmt.Errorf("%w: invalid host alias %q", ErrInvalidHostInput, oldAlias)
	}
	if err := validateHostConfigEntry(entry); err != nil {
		return err
	}
	targetPath, homeDir, err := resolveSSHConfigTargetPath(configFile)
	if err != nil {
		return err
	}
	info, err := os.Stat(targetPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: %s", ErrHostNotFound, oldAlias)
		}
		return fmt.Errorf("remotessh: stat ssh config %s: %w", targetPath, err)
	}
	if info.IsDir() {
		return fmt.Errorf("remotessh: ssh config %s is a directory", targetPath)
	}
	existing, err := os.ReadFile(targetPath)
	if err != nil {
		return fmt.Errorf("remotessh: read ssh config %s: %w", targetPath, err)
	}
	if entry.Alias != oldAlias {
		if parsed, parseErr := ParseSSHConfigWithOptions(ConfigOptions{
			ConfigFile: targetPath,
			HomeDir:    homeDir,
		}); parseErr == nil {
			for _, h := range parsed {
				if h.Alias == entry.Alias && canonicalPath(h.SourceFile) == canonicalPath(targetPath) {
					return fmt.Errorf("%w: %s", ErrHostExists, entry.Alias)
				}
			}
		}
	}

	lines := splitConfigLines(string(existing))
	start, end, err := findHostConfigBlock(lines, oldAlias)
	if err != nil {
		return err
	}

	newLines := splitConfigLines(formatHostConfigBlock(entry))
	updated := make([]string, 0, len(lines)-(end-start)+len(newLines))
	updated = append(updated, lines[:start]...)
	updated = append(updated, newLines...)
	updated = append(updated, lines[end:]...)
	return writeSSHConfigAtomic(targetPath, info.Mode().Perm(), []byte(strings.Join(updated, "")))
}

// RemoveHostConfig removes a single-alias Host block named alias from
// configFile (defaulting to ~/.ssh/config) while preserving all other blocks
// and comments.
func RemoveHostConfig(configFile, alias string) error {
	if !isConcreteHostAlias(alias) || strings.HasPrefix(alias, "-") || hasControlChars(alias) || strings.ContainsAny(alias, " \t\"") {
		return fmt.Errorf("%w: invalid host alias %q", ErrInvalidHostInput, alias)
	}
	targetPath, _, err := resolveSSHConfigTargetPath(configFile)
	if err != nil {
		return err
	}
	info, err := os.Stat(targetPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: %s", ErrHostNotFound, alias)
		}
		return fmt.Errorf("remotessh: stat ssh config %s: %w", targetPath, err)
	}
	if info.IsDir() {
		return fmt.Errorf("remotessh: ssh config %s is a directory", targetPath)
	}
	existing, err := os.ReadFile(targetPath)
	if err != nil {
		return fmt.Errorf("remotessh: read ssh config %s: %w", targetPath, err)
	}

	lines := splitConfigLines(string(existing))
	start, end, err := findHostConfigBlock(lines, alias)
	if err != nil {
		return err
	}
	// Clean up a single separating blank line beside the removed block.
	if end < len(lines) && strings.TrimSpace(lines[end]) == "" {
		end++
	} else if start > 0 && strings.TrimSpace(lines[start-1]) == "" {
		start--
	}

	updated := make([]string, 0, len(lines)-(end-start))
	updated = append(updated, lines[:start]...)
	updated = append(updated, lines[end:]...)
	return writeSSHConfigAtomic(targetPath, info.Mode().Perm(), []byte(strings.Join(updated, "")))
}

func resolveSSHConfigTargetPath(configFile string) (targetPath, homeDir string, err error) {
	homeDir, err = os.UserHomeDir()
	if err != nil && configFile == "" {
		return "", "", fmt.Errorf("remotessh: determine home directory: %w", err)
	}
	targetPath = expandTilde(configFile, homeDir)
	if targetPath == "" {
		targetPath = filepath.Join(homeDir, ".ssh", "config")
	}
	return filepath.Clean(targetPath), homeDir, nil
}

func formatHostConfigBlock(entry HostConfig) string {
	var block strings.Builder
	block.WriteString("Host ")
	block.WriteString(entry.Alias)
	block.WriteByte('\n')
	if entry.HostName != "" {
		block.WriteString("    HostName ")
		block.WriteString(entry.HostName)
		block.WriteByte('\n')
	}
	if entry.User != "" {
		block.WriteString("    User ")
		block.WriteString(entry.User)
		block.WriteByte('\n')
	}
	if entry.Port > 0 {
		block.WriteString("    Port ")
		block.WriteString(strconv.Itoa(entry.Port))
		block.WriteByte('\n')
	}
	if entry.IdentityFile != "" {
		block.WriteString("    IdentityFile ")
		block.WriteString(quoteSSHConfigValue(entry.IdentityFile))
		block.WriteByte('\n')
	}
	if entry.ProxyJump != "" {
		block.WriteString("    ProxyJump ")
		block.WriteString(entry.ProxyJump)
		block.WriteByte('\n')
	}
	return block.String()
}

func splitConfigLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.SplitAfter(s, "\n")
}

// findHostConfigBlock locates the line range [start, end) belonging to the
// single-alias Host block for alias, excluding trailing blank lines and
// leading comments that belong to the following Host/Match section.
func findHostConfigBlock(lines []string, alias string) (start, end int, err error) {
	start = -1
	for i, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		keyword, rest := splitSSHDirective(trimmed)
		if strings.EqualFold(keyword, "host") {
			patterns := splitSSHArgs(rest)
			if start >= 0 {
				end = trimTrailingSectionPrefix(lines, start, i)
				return start, end, nil
			}
			for _, pat := range patterns {
				if pat == alias {
					if len(patterns) != 1 {
						return 0, 0, fmt.Errorf("%w: %s", ErrMultiPatternHost, alias)
					}
					start = i
					break
				}
			}
			continue
		}
		if strings.EqualFold(keyword, "match") && start >= 0 {
			end = trimTrailingSectionPrefix(lines, start, i)
			return start, end, nil
		}
	}
	if start < 0 {
		return 0, 0, fmt.Errorf("%w: %s", ErrHostNotFound, alias)
	}
	end = len(lines)
	for end > start+1 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	return start, end, nil
}

func trimTrailingSectionPrefix(lines []string, start, nextSection int) int {
	end := nextSection
	// Keep comments immediately preceding the next section with that section,
	// along with trailing blank lines separating sections.
	for end > start+1 {
		trimmed := strings.TrimSpace(lines[end-1])
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			end--
			continue
		}
		break
	}
	return end
}

func writeSSHConfigAtomic(targetPath string, fileMode os.FileMode, content []byte) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("remotessh: create ssh config directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".config-tmp-*")
	if err != nil {
		return fmt.Errorf("remotessh: create temp ssh config: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(fileMode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("remotessh: chmod temp ssh config: %w", err)
	}
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("remotessh: write temp ssh config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("remotessh: sync temp ssh config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("remotessh: close temp ssh config: %w", err)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("remotessh: commit ssh config: %w", err)
	}
	cleanup = false
	return nil
}

func validateHostConfigEntry(e HostConfig) error {
	if !isConcreteHostAlias(e.Alias) || strings.HasPrefix(e.Alias, "-") || hasControlChars(e.Alias) || strings.ContainsAny(e.Alias, " \t\"") {
		return fmt.Errorf("%w: invalid host alias %q", ErrInvalidHostInput, e.Alias)
	}
	if e.HostName != "" && (strings.HasPrefix(e.HostName, "-") || hasControlChars(e.HostName) || strings.ContainsAny(e.HostName, " \t\"")) {
		return fmt.Errorf("%w: invalid HostName %q", ErrInvalidHostInput, e.HostName)
	}
	if e.User != "" && (strings.HasPrefix(e.User, "-") || hasControlChars(e.User) || strings.ContainsAny(e.User, " \t\"")) {
		return fmt.Errorf("%w: invalid User %q", ErrInvalidHostInput, e.User)
	}
	if e.Port < 0 || e.Port > 65535 {
		return fmt.Errorf("%w: invalid Port %d", ErrInvalidHostInput, e.Port)
	}
	if e.IdentityFile != "" && (hasControlChars(e.IdentityFile) || strings.ContainsRune(e.IdentityFile, '"')) {
		return fmt.Errorf("%w: invalid IdentityFile %q", ErrInvalidHostInput, e.IdentityFile)
	}
	if e.ProxyJump != "" && (strings.HasPrefix(e.ProxyJump, "-") || hasControlChars(e.ProxyJump) || strings.ContainsAny(e.ProxyJump, " \t\"")) {
		return fmt.Errorf("%w: invalid ProxyJump %q", ErrInvalidHostInput, e.ProxyJump)
	}
	return nil
}

func quoteSSHConfigValue(v string) string {
	if strings.ContainsAny(v, " \t") {
		return `"` + v + `"`
	}
	return v
}
