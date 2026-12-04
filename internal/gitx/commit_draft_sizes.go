package gitx

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type draftSizes struct {
	objects map[string]int64
	root    *os.Root
}

func (d draftDiff) sizes(ctx context.Context, changes []draftChange) (draftSizes, error) {
	objects, err := d.objectSizes(ctx, changes)
	if err != nil {
		return draftSizes{}, err
	}
	sizes := draftSizes{objects: objects}
	if d.all && d.repo.git.WSLDistro == "" && !d.repo.IsRemote() && len(changes) != 0 {
		if d.repo.trust != nil {
			if err := d.repo.trust.Validate(); err != nil {
				return draftSizes{}, err
			}
		}
		sizes.root, err = os.OpenRoot(d.repo.root)
		if err != nil {
			return draftSizes{}, err
		}
	}
	return sizes, nil
}

func (d draftDiff) objectSizes(ctx context.Context, changes []draftChange) (map[string]int64, error) {
	var input strings.Builder
	required := make(map[string]bool)
	add := func(oid string, mustExist bool) {
		if strings.Trim(oid, "0") == "" {
			return
		}
		if previous, seen := required[oid]; !seen {
			input.WriteString(oid)
			input.WriteByte('\n')
		} else {
			mustExist = mustExist || previous
		}
		required[oid] = mustExist
	}
	for _, c := range changes {
		if !c.isGitlink() && c.omission() == "" {
			add(c.oldOID, true)
			add(c.newOID, !d.all)
		}
	}
	sizes := make(map[string]int64)
	if input.Len() == 0 {
		return sizes, nil
	}
	options := draftCommandOptions()
	options.stdin = strings.NewReader(input.String())
	out, err := d.repo.runWith(ctx, options, "cat-file", "--batch-check=%(objectname) %(objecttype) %(objectsize)")
	if err != nil {
		return nil, err
	}
	for line := range strings.SplitSeq(strings.TrimSuffix(string(out), "\n"), "\n") {
		fields := strings.Fields(line)
		// Git can hash a worktree blob without storing it in the ODB.
		if len(fields) == 2 && fields[1] == "missing" && !required[fields[0]] {
			continue
		}
		if len(fields) != 3 || fields[1] != "blob" {
			return nil, fmt.Errorf("gitx: cannot read commit draft blob size: %q", line)
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("gitx: invalid commit draft blob size: %w", err)
		}
		sizes[fields[0]] = size
	}
	return sizes, nil
}

func (d draftDiff) sizeOmission(ctx context.Context, c draftChange, sizes draftSizes) (string, error) {
	if sizes.objects[c.oldOID] > draftLargeBlob {
		return "oversized file", nil
	}
	size, known := sizes.objects[c.newOID]
	if !known && d.all && c.newMode != draftAbsentMode {
		var err error
		size, err = d.worktreeSize(ctx, c.path, sizes.root)
		if err != nil {
			return "", fmt.Errorf("gitx: read worktree size of %q: %w", c.path, err)
		}
	}
	if size > draftLargeBlob {
		return "oversized file", nil
	}
	return "", nil
}

// Git runs shell aliases at the repository root. Pass the literal path as
// an argument to stat inside WSL so Windows never interprets the filename.
const draftWSLSizeAlias = "alias.huncrow-draft-size=!stat -c %s --"

func (d draftDiff) worktreeSize(ctx context.Context, name string, root *os.Root) (int64, error) {
	if root != nil {
		info, err := root.Lstat(filepath.FromSlash(name))
		if err != nil {
			return 0, err
		}
		return info.Size(), nil
	}
	out, err := d.repo.runWith(ctx, draftCommandOptions(), "-c", draftWSLSizeAlias, "huncrow-draft-size", "./"+name) // "./" keeps names like --help from being parsed as Git options.
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
}
