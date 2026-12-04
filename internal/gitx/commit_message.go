package gitx

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
)

// CommitTemplate reads the configured commit message template without its
// comment lines. It returns an empty string when no file is configured or found.
func (r *Repo) CommitTemplate(ctx context.Context) (string, error) {
	name, err := r.configValue(ctx, "commit.template", "--path")
	if err != nil || name == "" {
		return "", err
	}
	var data []byte
	if r.IsRemote() {
		style := r.Style()
		if !style.IsAbs(name) {
			name = style.Join(r.root, name)
		} else {
			name = style.Clean(name)
		}
		data, err = r.git.remote.ReadFile(ctx, name)
	} else {
		if r.git.WSLDistro == "" {
			name = nativePointerPath(r.root, filepath.FromSlash(name))
		} else {
			name, err = wslPointerPath(r.git.WSLDistro, r.root, name)
			if err != nil {
				return "", err
			}
		}
		data, err = readCommitTemplate(name)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	comment, err := r.configValue(ctx, "core.commentchar", "--default=#")
	if err != nil {
		return "", err
	}
	if strings.EqualFold(comment, "auto") {
		return string(data), nil // Git chooses a prefix absent from the message.
	}
	if comment == "" || strings.ContainsRune(comment, '\n') {
		return "", errors.New("gitx: invalid core.commentChar")
	}
	var message strings.Builder
	for line := range strings.Lines(string(data)) {
		if !strings.HasPrefix(line, comment) {
			message.WriteString(line)
		}
	}
	return message.String(), nil
}

func readCommitTemplate(name string) ([]byte, error) {
	name, err := filepath.EvalSymlinks(name)
	if err != nil {
		return nil, err
	}
	parent, err := os.OpenRoot(filepath.Dir(name))
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	file, _, err := fsutil.OpenRegular(parent, filepath.Base(name))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(file)
}

// RecentMessages returns up to n distinct messages authored by the configured
// email, newest first, across all refs except refs/stash.
// With no email configured it returns none.
func (r *Repo) RecentMessages(ctx context.Context, n int) ([]string, error) {
	if n <= 0 {
		return nil, nil
	}
	email, err := r.configValue(ctx, "user.email")
	if err != nil || email == "" {
		return nil, err
	}
	limit := min(n, math.MaxInt32/2) * 2
	out, err := r.run(ctx, "log", "--exclude=refs/stash", "--all", "--no-show-signature", "--no-use-mailmap",
		"--fixed-strings", "--author=<"+email+">", "-n", strconv.Itoa(limit), "--format=%B%x00", "--")
	if err != nil {
		return nil, err
	}
	var messages []string
	seen := make(map[string]bool)
	for entry := range strings.SplitSeq(string(out), "\x00") {
		message := strings.TrimSpace(entry)
		if message == "" || seen[message] {
			continue
		}
		seen[message] = true
		messages = append(messages, message)
		if len(messages) == n {
			break
		}
	}
	return messages, nil
}
