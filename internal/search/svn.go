package search

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/shellenv"
)

// svnTimeout bounds each svn run. It reads only the working copy
// database, so even a large working copy answers well within it.
const svnTimeout = 15 * time.Second

// svnIgnore holds the svn:ignore and svn:global-ignores rules of a
// Subversion working copy. Folders are slash-separated and relative to the
// listing root. It is not changed once read, so listings may share it.
type svnIgnore struct {
	local  map[string][]string // svn:ignore: names ignored among the folder's children.
	global []svnGlobalIgnore   // svn:global-ignores: names ignored anywhere under the folder.
}

type svnGlobalIgnore struct {
	prefix   string // The folder followed by a slash; "" for the root.
	patterns []string
}

// ignored reports whether a rule ignores rel, a slash-separated path
// relative to the listing root, or a folder it is in. The rules match names
// alone, so unlike svn they also ignore entries that are under version
// control.
func (s *svnIgnore) ignored(rel string) bool {
	if s == nil || rel == "." {
		return false
	}
	start := 0
	for {
		end := strings.IndexByte(rel[start:], '/')
		if end < 0 {
			end = len(rel)
		} else {
			end += start
		}
		dir := "."
		if start > 0 {
			dir = rel[:start-1]
		}
		if s.matches(dir, rel[start:end]) {
			return true
		}
		if end == len(rel) {
			return false
		}
		start = end + 1
	}
}

func (s *svnIgnore) matches(dir, name string) bool {
	if matchesAnyName(s.local[dir], name) {
		return true
	}
	for _, g := range s.global {
		if (g.prefix == "" || strings.HasPrefix(dir+"/", g.prefix)) && matchesAnyName(g.patterns, name) {
			return true
		}
	}
	return false
}

func matchesAnyName(patterns []string, name string) bool {
	for _, pattern := range patterns {
		if ok, _ := path.Match(pattern, name); ok {
			return true
		}
	}
	return false
}

// readSvnIgnore sets o.svnIgnore to the rules of the Subversion working copy
// root is in, or to nil when o.svn is empty, root is in none, or svn cannot
// read them.
func (o *listOptions) readSvnIgnore(ctx context.Context, root string) {
	o.svnIgnore = nil
	if o.svn == "" {
		return
	}
	db := svnDatabase(root)
	if db == "" {
		return
	}
	o.svnIgnore = svnRules.read(ctx, root, db, *o)
}

// svnDatabase returns the database of the nearest working copy that holds
// root, or "" when the nearest .svn folder has none, as in the per-folder
// layout of Subversion 1.6 and earlier, which current clients cannot read.
func svnDatabase(root string) string {
	for dir := root; ; {
		meta := filepath.Join(dir, ".svn")
		if info, err := os.Stat(meta); err == nil && info.IsDir() {
			db := filepath.Join(meta, "wc.db")
			if info, err := os.Stat(db); err == nil && info.Mode().IsRegular() {
				return db
			}
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// svnRules keeps the rules read for each root until the working copy
// database changes, so that a search does not run svn each time.
var svnRules svnRuleCache

type svnRuleCache struct {
	mu      sync.Mutex
	entries map[svnRuleKey]svnRuleEntry
}

type svnRuleKey struct{ root, svn string }

type svnRuleEntry struct {
	size  int64
	mod   time.Time
	rules *svnIgnore
}

func (c *svnRuleCache) read(ctx context.Context, root, db string, o listOptions) *svnIgnore {
	info, err := os.Stat(db)
	if err != nil {
		return nil
	}
	key := svnRuleKey{root, o.svn}
	c.mu.Lock()
	entry, ok := c.entries[key]
	c.mu.Unlock()
	if ok && entry.size == info.Size() && entry.mod.Equal(info.ModTime()) {
		return entry.rules
	}
	rules := loadSvnIgnore(ctx, root, o)
	if ctx.Err() != nil {
		return rules
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[svnRuleKey]svnRuleEntry)
	}
	// A failed run is kept too: without a client, running it again on each
	// search only finds the same.
	c.entries[key] = svnRuleEntry{size: info.Size(), mod: info.ModTime(), rules: rules}
	return rules
}

func loadSvnIgnore(ctx context.Context, root string, o listOptions) *svnIgnore {
	executable := o.svn
	if !filepath.IsAbs(executable) {
		// Never resolve a bare name against the workspace: a file named svn
		// in an untrusted folder must not run.
		found, err := shellenv.LookPath(o.env, executable)
		if err != nil {
			return nil
		}
		executable = found
	}
	// svn may exit with a warning after printing every property, so its
	// output is read whatever the exit; output cut short does not parse.
	rules := &svnIgnore{local: make(map[string][]string)}
	for _, p := range parseSvnProperties(runSvnPropget(ctx, root, executable, o.env, "svn:ignore", false), root) {
		if !p.inherited {
			rules.local[p.dir] = append(rules.local[p.dir], p.patterns...)
		}
	}
	// Subversion 1.8 added svn:global-ignores and --show-inherited-props;
	// older clients fail here and keep svn:ignore alone.
	for _, p := range parseSvnProperties(runSvnPropget(ctx, root, executable, o.env, "svn:global-ignores", true), root) {
		g := svnGlobalIgnore{patterns: p.patterns}
		if !p.inherited && p.dir != "." {
			g.prefix = p.dir + "/"
		}
		rules.global = append(rules.global, g)
	}
	if len(rules.local) == 0 && len(rules.global) == 0 {
		return nil
	}
	return rules
}

// runSvnPropget returns what svn propget --xml prints for name in root.
func runSvnPropget(ctx context.Context, root, executable string, env []string, name string, inherited bool) []byte {
	ctx, cancel := context.WithTimeout(ctx, svnTimeout)
	defer cancel()
	args := []string{"propget", name, "--recursive", "--xml", "--non-interactive"}
	if inherited {
		args = append(args, "--show-inherited-props")
	}
	// svn reports the paths of an absolute target as given, and the
	// trailing @ keeps an @ in root from reading as a peg revision.
	cmd := exec.CommandContext(ctx, executable, append(args, root+"@")...)
	cmd.Dir = root
	if env != nil {
		cmd.Env = append([]string(nil), env...)
	}
	hideConsole(cmd)
	out, _ := cmd.Output()
	return out
}

// svnProperty is one folder's ignore patterns from svn propget --xml.
type svnProperty struct {
	dir       string // Slash-separated and relative to the root; "." for the root.
	inherited bool   // Set on a folder above the root, or in the repository.
	patterns  []string
}

type svnPropertiesXML struct {
	Targets []struct {
		Path       string           `xml:"path,attr"`
		Properties []svnPropertyXML `xml:"property"`
		Inherited  []svnPropertyXML `xml:"inherited_property"`
	} `xml:"target"`
}

type svnPropertyXML struct {
	Encoding string `xml:"encoding,attr"`
	Value    string `xml:",chardata"`
}

// parseSvnProperties reads the output of svn propget --xml for the target
// root. svn names a property's own target by its absolute path, with
// forward slashes on Windows too, and an inherited one by the folder above
// root or the repository URL that sets it, so inherited properties apply
// at the root. Malformed output yields nothing.
func parseSvnProperties(out []byte, root string) []svnProperty {
	var doc svnPropertiesXML
	if err := xml.NewDecoder(bytes.NewReader(out)).Decode(&doc); err != nil {
		return nil
	}
	var result []svnProperty
	for _, target := range doc.Targets {
		for _, p := range target.Inherited {
			if patterns := svnPatterns(p); len(patterns) > 0 {
				result = append(result, svnProperty{dir: ".", inherited: true, patterns: patterns})
			}
		}
		dir, ok := svnTargetDir(target.Path, root)
		if !ok {
			continue
		}
		for _, p := range target.Properties {
			if patterns := svnPatterns(p); len(patterns) > 0 {
				result = append(result, svnProperty{dir: dir, patterns: patterns})
			}
		}
	}
	return result
}

// svnTargetDir converts the absolute path of a target to a slash-separated
// folder relative to root, reporting false for one outside root.
func svnTargetDir(target, root string) (string, bool) {
	native := filepath.FromSlash(target)
	if !filepath.IsAbs(native) {
		return "", false
	}
	rel, err := filepath.Rel(root, native)
	if err != nil || (rel != "." && !filepath.IsLocal(rel)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func svnPatterns(p svnPropertyXML) []string {
	value := p.Value
	if p.Encoding == "base64" {
		decoded, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(value), ""))
		if err != nil {
			return nil
		}
		value = string(decoded)
	}
	var patterns []string
	for line := range strings.FieldsFuncSeq(value, func(r rune) bool { return r == '\n' || r == '\r' }) {
		line = strings.TrimSpace(line)
		if line == "" || strings.Contains(line, "/") {
			continue
		}
		if _, err := path.Match(line, ""); err != nil {
			continue
		}
		patterns = append(patterns, line)
	}
	return patterns
}
