// Package remoteuri parses, validates, formats, and compares canonical SSH
// remote workspace and file URIs of the form ssh://<authority><posix-path>.
//
// All exported types and functions are pure and safe for concurrent use.
package remoteuri

import (
	"fmt"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode"
)

const remoteAuthorityPrefix = "ssh-remote+"

// Target identifies a POSIX path on an SSH remote authority.
//
// Authority preserves user, alias/host, and optional port with the host part
// normalized to lowercase. Path is a cleaned POSIX absolute path starting
// with "/" and remains strictly case-sensitive.
type Target struct {
	Authority string
	Path      string
}

// Parse strictly validates and parses an ssh://<authority><posix-path> URI.
// It rejects non-ssh schemes, empty or malformed authorities, missing paths,
// control characters, queries, fragments, invalid percent-escapes, and
// percent-encoded path separators or control characters.
func Parse(raw string) (Target, bool) {
	if raw == "" || strings.ContainsFunc(raw, unicode.IsControl) || strings.ContainsAny(raw, "?#") {
		return Target{}, false
	}
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok || !strings.EqualFold(scheme, "ssh") {
		return Target{}, false
	}
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 {
		return Target{}, false
	}
	auth, ok := normalizeAuthority(rest[:slash])
	if !ok {
		return Target{}, false
	}
	posixPath, ok := decodePOSIXPath(rest[slash:])
	if !ok {
		return Target{}, false
	}
	return Target{Authority: auth, Path: posixPath}, true
}

// Format validates authority and posixPath and returns the canonical
// ssh://<authority><posix-path> URI.
func Format(authority, posixPath string) (string, error) {
	auth, ok := normalizeAuthority(authority)
	if !ok {
		return "", fmt.Errorf("invalid SSH authority %q", authority)
	}
	if !strings.HasPrefix(posixPath, "/") {
		return "", fmt.Errorf("remote path must be an absolute POSIX path: %q", posixPath)
	}
	if strings.ContainsFunc(posixPath, unicode.IsControl) {
		return "", fmt.Errorf("remote path contains control characters: %q", posixPath)
	}
	return Target{Authority: auth, Path: path.Clean(posixPath)}.URI(), nil
}

// IsSSH reports whether raw is a valid canonicalizable SSH URI.
func IsSSH(raw string) bool {
	_, ok := Parse(raw)
	return ok
}

// Equal reports whether a and b are valid SSH URIs referring to the same
// remote target, comparing the authority host case-insensitively while
// comparing usernames and POSIX paths strictly case-sensitively.
func Equal(a, b string) bool {
	ta, okA := Parse(a)
	tb, okB := Parse(b)
	return okA && okB && ta == tb
}

// NormalizeAuthority validates and canonicalizes an SSH authority (such as
// "dev-box", "alice@10.0.0.5:2222", or "[::1]:2222"), normalizing the host
// part to lowercase while preserving username case.
func NormalizeAuthority(raw string) (string, bool) {
	return normalizeAuthority(raw)
}

// ParseRemoteAuthority parses a CLI --remote value of the form
// ssh-remote+<authority> and returns the normalized authority.
func ParseRemoteAuthority(flag string) (string, bool) {
	rawAuth, ok := strings.CutPrefix(flag, remoteAuthorityPrefix)
	if !ok {
		return "", false
	}
	return normalizeAuthority(rawAuth)
}

// URI returns the canonical percent-encoded ssh://<authority><posix-path> URI.
// It returns the empty string if t.Authority is empty.
func (t Target) URI() string {
	if t.Authority == "" {
		return ""
	}
	auth := t.Authority
	if canon, ok := normalizeAuthority(auth); ok {
		auth = canon
	}
	return "ssh://" + auth + escapePOSIXPath(cleanTargetPath(t.Path))
}

// BaseName returns t.Authority when t.Path is "/", or path.Base(t.Path) otherwise.
func (t Target) BaseName() string {
	p := cleanTargetPath(t.Path)
	if p == "/" {
		return t.Authority
	}
	return path.Base(p)
}

// Parent returns the cleaned POSIX parent directory of t.Path.
func (t Target) Parent() string {
	return path.Dir(cleanTargetPath(t.Path))
}

// WithPath returns a copy of t with Path replaced by the cleaned POSIX path.
func (t Target) WithPath(posixPath string) Target {
	t.Path = cleanTargetPath(posixPath)
	return t
}

func cleanTargetPath(p string) string {
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return path.Clean(p)
}

func decodePOSIXPath(rawPath string) (string, bool) {
	if !strings.HasPrefix(rawPath, "/") {
		return "", false
	}
	if rawPath == "/" {
		return "/", true
	}
	rawSegments := strings.Split(rawPath[1:], "/")
	segments := make([]string, len(rawSegments))
	for i, rawSeg := range rawSegments {
		seg, err := url.PathUnescape(rawSeg)
		if err != nil {
			return "", false
		}
		if strings.ContainsRune(seg, '/') || strings.ContainsFunc(seg, unicode.IsControl) {
			return "", false
		}
		segments[i] = seg
	}
	return path.Clean("/" + strings.Join(segments, "/")), true
}

func escapePOSIXPath(cleanPath string) string {
	if cleanPath == "/" {
		return "/"
	}
	segments := strings.Split(cleanPath[1:], "/")
	for i, seg := range segments {
		segments[i] = url.PathEscape(seg)
	}
	return "/" + strings.Join(segments, "/")
}

func normalizeAuthority(raw string) (string, bool) {
	if raw == "" || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", false
	}
	var user, hostPort string
	if at := strings.IndexByte(raw, '@'); at >= 0 {
		if at == 0 || strings.IndexByte(raw[at+1:], '@') >= 0 {
			return "", false
		}
		user = raw[:at]
		hostPort = raw[at+1:]
		if !validSSHUser(user) {
			return "", false
		}
	} else {
		hostPort = raw
	}
	canonHostPort, ok := normalizeHostPort(hostPort)
	if !ok {
		return "", false
	}
	if user != "" {
		return user + "@" + canonHostPort, true
	}
	return canonHostPort, true
}

func validSSHUser(user string) bool {
	if user == "" || user == "." || user == ".." || user[0] == '-' {
		return false
	}
	for i := 0; i < len(user); i++ {
		c := user[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '.' && c != '_' && c != '-' && c != '+' && c != '$' {
			return false
		}
	}
	return true
}

func normalizeHostPort(hostPort string) (string, bool) {
	if hostPort == "" {
		return "", false
	}
	if strings.HasPrefix(hostPort, "[") {
		end := strings.IndexByte(hostPort, ']')
		if end <= 1 {
			return "", false
		}
		addr, err := netip.ParseAddr(hostPort[1:end])
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return "", false
		}
		canonHost := "[" + addr.String() + "]"
		rest := hostPort[end+1:]
		if rest == "" {
			return canonHost, true
		}
		if !strings.HasPrefix(rest, ":") {
			return "", false
		}
		port, ok := validatePort(rest[1:])
		if !ok {
			return "", false
		}
		return canonHost + ":" + port, true
	}

	if strings.ContainsAny(hostPort, "[]") {
		return "", false
	}
	host := hostPort
	var port string
	if colon := strings.IndexByte(hostPort, ':'); colon >= 0 {
		if strings.IndexByte(hostPort[colon+1:], ':') >= 0 {
			return "", false
		}
		host = hostPort[:colon]
		var ok bool
		port, ok = validatePort(hostPort[colon+1:])
		if !ok {
			return "", false
		}
	}
	if !validSSHHost(host) {
		return "", false
	}
	canonHost := strings.ToLower(host)
	if port != "" {
		return canonHost + ":" + port, true
	}
	return canonHost, true
}

func validSSHHost(host string) bool {
	if host == "" || len(host) > 253 || host[0] == '-' || host[0] == '.' || strings.Contains(host, "..") {
		return false
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '-' && c != '.' && c != '_' {
			return false
		}
	}
	return true
}

func validatePort(raw string) (string, bool) {
	if raw == "" || raw[0] < '1' || raw[0] > '9' {
		return "", false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return "", false
		}
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1 || port > 65535 {
		return "", false
	}
	return raw, true
}
