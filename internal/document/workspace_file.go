package document

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/workspace"
)

// File encapsulates a path and its original access scope. A nil Workspace
// denotes a document the user explicitly opened outside workspace navigation.
// When ExternalRemote is true on a remote Workspace, Load, Check, and Stat
// access the remote host via Workspace.ReadExternal / StatExternal (read-only)
// and never fall back to local filesystem calls.
type File struct {
	Path           string
	Workspace      *workspace.Workspace
	ExternalRemote bool
}

// ScanText reads a file for matching in a local workspace. It keeps the disk
// stamp and decoded LF text and omits editor metadata such as indentation and
// write access. If mayMatchUTF8 rejects a UTF-8 file without a BOM, the result
// still has Kind Text but its Text is empty. The probe must treat bytes as
// read-only and account for CRLF normalization.
// Outside a local workspace it uses the standard text-only load.
func (f File) ScanText(o LoadOptions, mayMatchUTF8 func([]byte) bool) (*Doc, error) {
	o.TextOnly = true
	if f.Workspace != nil && !f.Workspace.IsRemote() && !f.ExternalRemote {
		o.scan = &textScan{mayMatchUTF8: mayMatchUTF8}
	}
	return f.Load(o)
}

// Load identifies and decodes the file within its original access scope.
func (f File) Load(o LoadOptions) (*Doc, error) {
	if f.ExternalRemote {
		return f.loadExternalRemote(o)
	}
	if f.Workspace == nil {
		return Load(f.Path, o)
	}
	o, err := normalizeLoadOptions(o)
	if err != nil {
		return nil, err
	}
	ctx := o.Context
	if ctx == nil {
		ctx = context.Background()
	}
	opts := workspace.ReadFileOptions{
		MaxSize:       o.MaxSize,
		ReadOnlyOver:  o.ReadOnlyOver,
		CheckReadOnly: o.scan == nil,
		ProbeMedia:    true,
	}
	if o.TextOnly {
		style := f.Workspace.Style()
		opts.ContentProbe = func(head []byte) bool { return detectKindWithStyle(f.Path, head, style) != Text }
	}
	res, err := f.Workspace.ReadFile(ctx, f.Path, opts)
	if err != nil {
		return nil, mapDocumentError(err)
	}
	return f.decodeReadResult(res, o, false)
}

func (f File) loadExternalRemote(o LoadOptions) (*Doc, error) {
	if f.Workspace == nil {
		return nil, fmt.Errorf("document: remote external file requires a remote workspace: %w", errors.ErrUnsupported)
	}
	o, err := normalizeLoadOptions(o)
	if err != nil {
		return nil, err
	}
	ctx := o.Context
	if ctx == nil {
		ctx = context.Background()
	}
	res, err := f.Workspace.ReadExternal(ctx, f.Path, workspace.ReadFileOptions{
		MaxSize:      o.MaxSize,
		ReadOnlyOver: o.ReadOnlyOver,
		ProbeMedia:   true,
	})
	if err != nil {
		return nil, mapDocumentError(err)
	}
	return f.decodeReadResult(res, o, true)
}

func (f File) decodeReadResult(res workspace.FileReadResult, o LoadOptions, forceReadOnly bool) (*Doc, error) {
	stamp := Stamp{
		Size:            res.Size,
		ModTime:         res.ModTime,
		WorkspaceTarget: res.Target,
	}
	switch res.Media {
	case workspace.FileMediaVideo:
		return &Doc{Path: f.Path, Kind: Video, ReadOnly: true, Stamp: stamp}, nil
	case workspace.FileMediaAudio:
		return &Doc{Path: f.Path, Kind: Audio, ReadOnly: true, Stamp: stamp}, nil
	}
	if res.TooLarge {
		return &Doc{Path: f.Path, Kind: TooLarge, ReadOnly: true, Stamp: stamp}, nil
	}
	if res.Rejected {
		return &Doc{Path: f.Path, Kind: Binary, ReadOnly: true, Stamp: stamp}, nil
	}

	style := f.Workspace.Style()
	// Fallback media detection in case a custom backend returned raw bytes without probing.
	if kind, matches := mediaFormatWithStyle(f.Path, style); matches != nil && matches(res.Data) {
		return &Doc{Path: f.Path, Kind: kind, ReadOnly: true, Stamp: stamp}, nil
	}

	size := int64(len(res.Data))
	if size > o.MaxSize {
		return &Doc{Path: f.Path, Kind: TooLarge, ReadOnly: true, Stamp: stamp}, nil
	}
	sum := res.Sum
	if sum == ([32]byte{}) {
		sum = sha256.Sum256(res.Data)
	}
	stamp.Size = size
	stamp.Sum = sum

	doc, err := decodeDocumentWithStyle(f.Path, res.Data, o, style)
	if err != nil {
		return nil, err
	}
	stamp.lossy = doc.Lossy
	doc.Path = f.Path
	doc.Stamp = stamp
	doc.ReadOnly = forceReadOnly || res.ReadOnly || size > o.ReadOnlyOver
	return doc, nil
}

// Check compares scoped files without following a newly redirected link.
func (f File) Check(stamp Stamp) (State, error) {
	return f.CheckContext(context.Background(), stamp)
}

// CheckContext compares scoped files with cancellation support.
func (f File) CheckContext(ctx context.Context, stamp Stamp) (State, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if f.ExternalRemote {
		return f.checkExternalRemote(ctx, stamp)
	}
	if f.Workspace == nil {
		return Check(f.Path, stamp)
	}
	res, err := f.Workspace.CheckFile(ctx, f.Path, toWorkspaceStamp(stamp))
	if err != nil {
		return Modified, mapDocumentError(err)
	}
	switch res.State {
	case workspace.FileUnchanged:
		return Unchanged, nil
	case workspace.FileDeleted:
		return Deleted, nil
	default:
		return Modified, nil
	}
}

func (f File) checkExternalRemote(ctx context.Context, stamp Stamp) (State, error) {
	if f.Workspace == nil {
		return Modified, fmt.Errorf("document: remote external file requires a remote workspace: %w", errors.ErrUnsupported)
	}
	if stamp.Sum == ([32]byte{}) {
		st, err := f.Workspace.StatExternal(ctx, f.Path)
		if errors.Is(err, fs.ErrNotExist) {
			return Deleted, nil
		}
		if err != nil {
			return Modified, mapDocumentError(err)
		}
		if !st.Exists {
			return Deleted, nil
		}
		if st.IsRegular && st.Size == stamp.Size && st.ModTime.Equal(stamp.ModTime) {
			return Unchanged, nil
		}
		return Modified, nil
	}
	res, err := f.Workspace.ReadExternal(ctx, f.Path, workspace.ReadFileOptions{HashOnly: true})
	if errors.Is(err, fs.ErrNotExist) {
		return Deleted, nil
	}
	if err != nil {
		return Modified, mapDocumentError(err)
	}
	sum := res.Sum
	if sum == ([32]byte{}) {
		sum = sha256.Sum256(res.Data)
	}
	if res.Size != stamp.Size || sum != stamp.Sum {
		return Modified, nil
	}
	return Unchanged, nil
}

// Stat computes the current fingerprint using only the file's original scope.
func (f File) Stat() (Stamp, error) {
	return f.StatContext(context.Background())
}

// StatContext computes the current fingerprint with cancellation support.
func (f File) StatContext(ctx context.Context) (Stamp, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if f.ExternalRemote {
		if f.Workspace == nil {
			return Stamp{}, fmt.Errorf("document: remote external file requires a remote workspace: %w", errors.ErrUnsupported)
		}
		res, err := f.Workspace.ReadExternal(ctx, f.Path, workspace.ReadFileOptions{HashOnly: true})
		if err != nil {
			return Stamp{}, mapDocumentError(err)
		}
		sum := res.Sum
		if sum == ([32]byte{}) {
			sum = sha256.Sum256(res.Data)
		}
		return Stamp{Size: res.Size, ModTime: res.ModTime, Sum: sum}, nil
	}
	if f.Workspace == nil {
		return Stat(f.Path)
	}
	res, err := f.Workspace.ReadFile(ctx, f.Path, workspace.ReadFileOptions{HashOnly: true})
	if err != nil {
		return Stamp{}, mapDocumentError(err)
	}
	sum := res.Sum
	if sum == ([32]byte{}) {
		sum = sha256.Sum256(res.Data)
	}
	return Stamp{
		Size:            res.Size,
		ModTime:         res.ModTime,
		Sum:             sum,
		WorkspaceTarget: res.Target,
	}, nil
}

// Save writes text atomically within the file's original access scope.
func (f File) Save(text string, enc Encoding, eol EOL, expect Stamp, o SaveOptions) (Stamp, error) {
	if f.ExternalRemote {
		return Stamp{}, &fs.PathError{Op: "save", Path: f.Path, Err: errors.Join(ErrReadOnly, fs.ErrPermission)}
	}
	if f.Workspace == nil {
		return Save(f.Path, text, enc, eol, expect, o)
	}
	data, err := prepareSaveBytes(text, enc, eol, expect, o)
	if err != nil {
		return Stamp{}, err
	}
	create := o.createsFile(expect)
	ctx := o.Context
	if ctx == nil {
		ctx = context.Background()
	}
	var expectPtr *workspace.FileStamp
	if expect != (Stamp{}) {
		wsStamp := toWorkspaceStamp(expect)
		expectPtr = &wsStamp
	}
	saved, err := f.Workspace.WriteFile(ctx, f.Path, data, expectPtr, workspace.WriteFileOptions{
		Perm:            newFileMode,
		Force:           o.Force,
		CreateOnly:      create,
		MaxEditableSize: defaultReadOnlyOver,
		CheckReadOnly:   true,
		ValidateExisting: func(raw []byte) error {
			_, _, lossy, err := decodeText(raw, o.SourceEncoding, enc)
			if err != nil {
				return err
			}
			if lossy {
				return ErrLossy
			}
			return nil
		},
	})
	if err != nil {
		return Stamp{}, mapDocumentError(err)
	}
	return Stamp{
		Size:            saved.Size,
		ModTime:         saved.ModTime,
		Sum:             saved.Sum,
		WorkspaceTarget: saved.Target,
	}, nil
}

func toWorkspaceStamp(s Stamp) workspace.FileStamp {
	return workspace.FileStamp{
		Size:    s.Size,
		ModTime: s.ModTime,
		Sum:     s.Sum,
		Target:  s.WorkspaceTarget,
	}
}

func mapDocumentError(err error) error {
	if err == nil {
		return nil
	}
	var joined []error
	if errors.Is(err, workspace.ErrConflict) && !errors.Is(err, ErrConflict) {
		joined = append(joined, ErrConflict)
	}
	if errors.Is(err, workspace.ErrReadOnly) && !errors.Is(err, ErrReadOnly) {
		joined = append(joined, ErrReadOnly)
	}
	if errors.Is(err, fsutil.ErrNotRegular) && !errors.Is(err, ErrNotText) {
		joined = append(joined, ErrNotText)
	}
	if len(joined) == 0 {
		return err
	}
	joined = append(joined, err)
	return errors.Join(joined...)
}
