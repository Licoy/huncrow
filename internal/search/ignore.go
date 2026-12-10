package search

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
)

type ignoreRule struct {
	pattern glob
	negate  bool
}

type ignoreRules struct {
	prefix  string
	pattern []ignoreRule
	parent  *ignoreRules
}

type ignoreDirectory struct {
	rules   *ignoreRules
	ignored bool
}

type ignoreMatcher struct {
	files   *os.Root
	links   *linkedDirs // Directories a listing of listed follows links into.
	listed  *os.Root
	prefix  string
	gitOnly bool
	exclude []ignoreRule
	dirs    map[string]ignoreDirectory
}

func newIgnoreMatcher(root string, gitOnly bool) (*ignoreMatcher, error) {
	repo, err := findGitRoot(root)
	if err != nil {
		return nil, err
	}
	m := &ignoreMatcher{gitOnly: gitOnly, dirs: make(map[string]ignoreDirectory)}
	base := root
	if repo != "" {
		base = repo
		if rel, err := filepath.Rel(repo, root); err != nil {
			return nil, err
		} else if rel != "." {
			m.prefix = filepath.ToSlash(rel) + "/"
		}
		if !gitOnly {
			m.exclude, err = gitExclude(repo)
			if err != nil {
				return nil, err
			}
		}
	}
	m.files, err = os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	return m, nil
}

func workspaceIgnoreMatcher(files *os.Root, gitOnly bool) *ignoreMatcher {
	return &ignoreMatcher{files: files, gitOnly: gitOnly, dirs: make(map[string]ignoreDirectory)}
}

func (m *ignoreMatcher) close() error {
	return m.files.Close()
}

func (m *ignoreMatcher) ignored(rel string, isDir bool) (bool, error) {
	if rel == "." {
		if m.prefix == "" {
			return false, nil
		}
		rel = strings.TrimSuffix(m.prefix, "/")
	} else {
		rel = m.prefix + rel
	}
	dir, err := m.directory(path.Dir(rel))
	if err != nil {
		return false, err
	}
	return dir.ignored || dir.rules.ignores(rel, isDir), nil
}

func (m *ignoreMatcher) directory(rel string) (ignoreDirectory, error) {
	if dir, ok := m.dirs[rel]; ok {
		return dir, nil
	}
	var dir ignoreDirectory
	if rel != "." {
		parent, err := m.directory(path.Dir(rel))
		if err != nil {
			return dir, err
		}
		dir.rules = parent.rules
		// Once a parent is ignored, its descendants cannot be re-included.
		dir.ignored = parent.ignored || parent.rules.ignores(rel, true)
	}
	if !dir.ignored {
		rules, err := m.directoryRules(rel)
		if err != nil {
			return dir, err
		}
		if len(rules) > 0 {
			var prefix string
			if rel != "." {
				prefix = rel + "/"
			}
			dir.rules = &ignoreRules{prefix: prefix, pattern: rules, parent: dir.rules}
		}
	}
	m.dirs[rel] = dir
	return dir, nil
}

func (m *ignoreMatcher) directoryRules(rel string) ([]ignoreRule, error) {
	var rules []ignoreRule
	if rel == "." {
		rules = m.exclude
	}
	files, dir := m.files, filepath.FromSlash(rel)
	if listed, ok := strings.CutPrefix(rel+"/", m.prefix); ok && m.links != nil {
		// Rules behind a followed link are read from the linked directory.
		if root, name := m.links.root(m.listed, strings.TrimSuffix(listed, "/")); root != m.listed {
			files, dir = root, name
		}
	}
	for _, name := range []string{".gitignore", ".ignore"} {
		if m.gitOnly && name == ".gitignore" {
			continue
		}
		raw, err := readIgnoreFile(files, filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		rules = append(rules, parseIgnoreRules(raw)...)
	}
	return rules, nil
}

func (rules *ignoreRules) ignores(rel string, isDir bool) bool {
	for current := rules; current != nil; current = current.parent {
		parts := strings.Split(strings.TrimPrefix(rel, current.prefix), "/")
		for i := len(current.pattern) - 1; i >= 0; i-- {
			rule := current.pattern[i]
			if rule.pattern.matches(parts, isDir, false) {
				return !rule.negate
			}
		}
	}
	return false
}

// readIgnoreFile reads the rules at name, none when the file is missing
// or cannot be read.
func readIgnoreFile(files *os.Root, name string) ([]byte, error) {
	info, err := files.Lstat(name)
	if missingEntry(err) || errors.Is(err, fs.ErrPermission) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil
	}
	raw, err := files.ReadFile(name)
	if missingEntry(err) || errors.Is(err, fs.ErrPermission) {
		return nil, nil
	}
	return raw, err
}

func parseIgnoreRules(raw []byte) []ignoreRule {
	var result []ignoreRule
	text := strings.TrimPrefix(string(raw), "\ufeff")
	for line := range strings.SplitSeq(text, "\n") {
		line = trimIgnoreSpaces(strings.TrimSuffix(line, "\r"))
		if line == "" || line[0] == '#' {
			continue
		}
		line, negate := strings.CutPrefix(line, "!")
		if line == "" {
			continue
		}
		pattern, err := parseGlob(normalizeIgnoreClass(line))
		if err == nil {
			result = append(result, ignoreRule{pattern: pattern, negate: negate})
		}
	}
	return result
}

func trimIgnoreSpaces(line string) string {
	for end := len(line); end > 0 && line[end-1] == ' '; end-- {
		i := end - 2
		for i >= 0 && line[i] == '\\' {
			i--
		}
		if (end-2-i)%2 == 1 {
			return line
		}
		line = line[:end-1]
	}
	return line
}

// Git accepts ! at the beginning of a negated range; path.Match uses ^.
func normalizeIgnoreClass(pattern string) string {
	if !strings.Contains(pattern, "[!") {
		return pattern
	}
	value := []byte(pattern)
	inClass := false
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case '\\':
			i++
		case ']':
			inClass = false
		case '[':
			if !inClass && i+1 < len(value) && value[i+1] == '!' {
				value[i+1] = '^'
			}
			inClass = true
		}
	}
	return string(value)
}

func findGitRoot(root string) (string, error) {
	for dir := root; ; dir = filepath.Dir(dir) {
		info, err := os.Lstat(filepath.Join(dir, ".git"))
		if err == nil && (info.IsDir() || info.Mode().IsRegular() || info.Mode()&fs.ModeSymlink != 0) {
			return dir, nil
		}
		if err != nil && !missingEntry(err) {
			return "", err
		}
		if filepath.Dir(dir) == dir {
			return "", nil
		}
	}
}

func gitExclude(repo string) ([]ignoreRule, error) {
	dir := filepath.Join(repo, ".git")
	info, err := os.Stat(dir)
	if missingEntry(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if info.Mode().IsRegular() {
		raw, err := os.ReadFile(dir)
		if err != nil {
			return nil, err
		}
		target, ok := strings.CutPrefix(strings.TrimRight(string(raw), "\r\n"), "gitdir: ")
		if !ok || target == "" {
			return nil, nil
		}
		dir = gitMetadataPath(repo, target)
	}
	common, err := readGitMetadata(dir, "commondir")
	if err != nil {
		return nil, err
	}
	if len(common) > 0 {
		dir = gitMetadataPath(dir, strings.TrimRight(string(common), "\r\n"))
	}
	raw, err := readGitMetadata(dir, filepath.Join("info", "exclude"))
	return parseIgnoreRules(raw), err
}

func readGitMetadata(dir, name string) ([]byte, error) {
	files, err := os.OpenRoot(dir)
	if missingEntry(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	raw, err := readIgnoreFile(files, name)
	return raw, errors.Join(err, files.Close())
}

func gitMetadataPath(dir, target string) string {
	if filepath.IsAbs(target) {
		return target
	}
	return filepath.Join(dir, target)
}

func missingEntry(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}
