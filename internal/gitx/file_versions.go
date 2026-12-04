package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
)

var (
	errUnmergedFile = errors.New("gitx: index path is unmerged")
	errNonLineFile  = errors.New("gitx: path is not a file")
)

const noFileMonitor = "core.fsmonitor="

// FileVersions holds a file's HEAD, index, and raw working-tree content. Missing
// sides have false presence flags and nil content. Mode is the index mode, or
// empty when the file is absent from the index. Treat the byte slices as
// immutable while sharing the snapshot.
type FileVersions struct {
	Head, Index, Worktree       []byte
	InHead, InIndex, InWorktree bool
	Mode                        string
}

type fileVersionState struct {
	FileVersions
	headMode string
	worktree fs.FileInfo
}

// FileVersions reads the three versions of rel while holding the repository's
// write lock against other Repo operations.
func (r *Repo) FileVersions(ctx context.Context, rel string) (FileVersions, error) {
	if r.IsRemote() {
		var versions FileVersions
		err := r.write(ctx, func() error {
			var err error
			versions, err = r.remoteFileVersions(ctx, rel)
			return err
		})
		return versions, err
	}
	var state fileVersionState
	err := r.write(ctx, func() (err error) {
		root, err := r.openLineRoot(rel)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, root.Close()) }()
		state, err = r.fileVersions(ctx, root, rel)
		return err
	})
	return state.FileVersions, err
}

func (r *Repo) remoteFileVersions(ctx context.Context, rel string) (FileVersions, error) {
	abs, err := r.Abs(rel)
	if err != nil {
		return FileVersions{}, err
	}
	if _, err := discardPath(rel); err != nil {
		return FileVersions{}, outsideRepo(rel)
	}
	if r.trust != nil {
		if err := r.git.ValidateIdentity(ctx, *r.trust); err != nil {
			return FileVersions{}, err
		}
	}
	index, err := r.readFileObject(ctx, rel, "")
	if err != nil {
		return FileVersions{}, err
	}
	var head fileObject
	rev, err := r.head(ctx)
	if err == nil {
		head, err = r.readFileObject(ctx, rel, rev)
	}
	if err != nil && !errors.Is(err, ErrNoCommits) {
		return FileVersions{}, err
	}
	out := FileVersions{
		InHead:  head.oid != "",
		InIndex: index.oid != "",
		Mode:    index.mode,
	}
	out.Head, err = r.readFileBlob(ctx, head)
	if err != nil {
		return FileVersions{}, err
	}
	if head.oid != index.oid {
		out.Index, err = r.readFileBlob(ctx, index)
		if err != nil {
			return FileVersions{}, err
		}
	} else if index.oid != "" {
		out.Index = append([]byte{}, out.Head...)
	}
	for parent := path.Dir(rel); parent != "."; parent = path.Dir(parent) {
		st, err := r.git.remote.Stat(ctx, r.Style().Join(r.root, parent, ".git"))
		if err == nil && st.Exists {
			return FileVersions{}, fmt.Errorf("gitx: %q is inside a nested Git worktree: %w", rel, errNonLineFile)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return FileVersions{}, err
		}
	}
	info, err := r.git.remote.Stat(ctx, abs)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.Exists) {
		return out, nil
	}
	if err != nil {
		return FileVersions{}, err
	}
	if info.IsDir {
		return FileVersions{}, fmt.Errorf("gitx: %q is a directory: %w", rel, errNonLineFile)
	}
	data, err := r.git.remote.ReadFile(ctx, abs)
	if err != nil {
		return FileVersions{}, err
	}
	out.Worktree = data
	out.InWorktree = true
	return out, nil
}

func (r *Repo) openLineRoot(rel string) (*os.Root, error) {
	if _, err := r.Abs(rel); err != nil {
		return nil, err
	}
	if _, err := discardPath(rel); err != nil {
		return nil, outsideRepo(rel)
	}
	if r.trust != nil {
		if err := r.trust.Validate(); err != nil {
			return nil, err
		}
	}
	return os.OpenRoot(r.root)
}

func (r *Repo) fileVersions(ctx context.Context, root *os.Root, rel string) (fileVersionState, error) {
	index, err := r.readFileObject(ctx, rel, "")
	if err != nil {
		return fileVersionState{}, err
	}
	var head fileObject
	rev, err := r.head(ctx)
	if err == nil {
		head, err = r.readFileObject(ctx, rel, rev)
	}
	if err != nil && !errors.Is(err, ErrNoCommits) {
		return fileVersionState{}, err
	}
	state := fileVersionState{headMode: head.mode}
	state.Head, err = r.readFileBlob(ctx, head)
	if err != nil {
		return fileVersionState{}, err
	}
	if head.oid != index.oid {
		state.Index, err = r.readFileBlob(ctx, index)
		if err != nil {
			return fileVersionState{}, err
		}
	} else if index.oid != "" {
		state.Index = append([]byte{}, state.Head...)
	}
	state.InHead, state.InIndex, state.Mode = head.oid != "", index.oid != "", index.mode
	state.worktree, err = r.lineWorktreeInfo(root, rel)
	if err != nil {
		return fileVersionState{}, err
	}
	state.Worktree, err = readWorktreeFile(root, rel, state.worktree)
	if err != nil {
		return fileVersionState{}, err
	}
	state.InWorktree = state.worktree != nil
	return state, r.verifyLineWorktree(root, rel, state.worktree)
}

func (r *Repo) readFileObject(ctx context.Context, rel, rev string) (fileObject, error) {
	out, err := r.listFileObjects(ctx, rel, rev)
	if err != nil {
		return fileObject{}, err
	}
	entry, err := findFileObject(out, rel, rev == "")
	if err != nil {
		return fileObject{}, err
	}
	if entry.directory {
		return fileObject{}, fmt.Errorf("gitx: %q is a directory in Git: %w", rel, errNonLineFile)
	}
	switch entry.mode {
	case "", "100644", "100755", "120000":
		return entry, nil
	default:
		return fileObject{}, fmt.Errorf("gitx: cannot read %q with Git mode %s: %w", rel, entry.mode, errNonLineFile)
	}
}

var gitGlobEscaper = strings.NewReplacer("\\", "\\\\", "*", "\\*", "?", "\\?", "[", "\\[")

func (r *Repo) listFileObjects(ctx context.Context, rel, rev string) ([]byte, error) {
	if rev != "" {
		args := []string{"--literal-pathspecs", "ls-tree", "-z", "--full-tree", rev, "--", rel}
		for parent := path.Dir(rel); parent != "."; parent = path.Dir(parent) {
			args = append(args, parent)
		}
		return r.run(ctx, args...)
	}
	// A literal directory pathspec considers all descendants. Globs ending
	// in * find a gitlink at the ancestor without walking its descendants.
	opts := commandOptions{env: []string{"GIT_GLOB_PATHSPECS=0", "GIT_NOGLOB_PATHSPECS=0", "GIT_ICASE_PATHSPECS=0"}}
	args := []string{"--no-literal-pathspecs", "-c", noFileMonitor, "ls-files", "--stage", "-z", "--", ":(top,literal)" + rel}
	for parent := path.Dir(rel); parent != "."; parent = path.Dir(parent) {
		args = append(args, ":(top,glob)"+gitGlobEscaper.Replace(parent)+"*")
	}
	return r.runWith(ctx, opts, args...)
}

func (r *Repo) readFileBlob(ctx context.Context, entry fileObject) ([]byte, error) {
	if entry.oid == "" {
		return nil, nil
	}
	data, err := r.run(ctx, "cat-file", "blob", entry.oid)
	if data == nil && err == nil {
		data = []byte{}
	}
	return data, err
}

func (r *Repo) lineWorktreeInfo(root *os.Root, rel string) (fs.FileInfo, error) {
	info, err := r.discardFile(root, rel)
	if err != nil {
		return nil, err
	}
	for parent := path.Dir(rel); parent != "."; parent = path.Dir(parent) {
		_, err := root.Lstat(filepath.FromSlash(path.Join(parent, ".git")))
		if err == nil {
			return nil, fmt.Errorf("gitx: %q is inside a nested Git worktree: %w", rel, errNonLineFile)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return info, nil
}

func (r *Repo) verifyLineWorktree(root *os.Root, rel string, want fs.FileInfo) error {
	current, err := r.lineWorktreeInfo(root, rel)
	if errors.Is(err, errNonLineFile) {
		return errors.Join(ErrChanged, err)
	}
	if err == nil && !sameDiscardFile(current, want) {
		err = ErrChanged
	}
	return err
}

func readWorktreeFile(root *os.Root, rel string, want fs.FileInfo) (_ []byte, err error) {
	if want == nil {
		return nil, nil
	}
	name := filepath.FromSlash(rel)
	if want.Mode()&fs.ModeSymlink != 0 {
		target, err := root.Readlink(name)
		return []byte(target), err
	}
	file, got, err := fsutil.OpenRegular(root, name)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	if !sameDiscardFile(got, want) {
		return nil, ErrChanged
	}
	return io.ReadAll(file)
}

func gitWorktreeMode(info fs.FileInfo) string {
	switch {
	case info == nil:
		return ""
	case info.Mode()&fs.ModeSymlink != 0:
		return "120000"
	case info.Mode()&0o100 != 0:
		return "100755"
	default:
		return "100644"
	}
}

func (r *Repo) checkedLineVersions(ctx context.Context, root *os.Root, rel string, from FileVersions, checkHead bool) (fileVersionState, error) {
	current, err := r.fileVersions(ctx, root, rel)
	if errors.Is(err, errUnmergedFile) || errors.Is(err, errNonLineFile) {
		return fileVersionState{}, errors.Join(ErrChanged, err)
	}
	if err != nil {
		return fileVersionState{}, err
	}
	if !current.matches(from, checkHead) {
		return fileVersionState{}, ErrChanged
	}
	return current, nil
}

func (s fileVersionState) matches(from FileVersions, checkHead bool) bool {
	return s.Mode == from.Mode &&
		s.InIndex == from.InIndex && bytes.Equal(s.Index, from.Index) &&
		s.InWorktree == from.InWorktree && bytes.Equal(s.Worktree, from.Worktree) &&
		(!checkHead || s.InHead == from.InHead && bytes.Equal(s.Head, from.Head))
}
