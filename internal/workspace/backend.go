package workspace

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"strings"
	"time"
)

const (
	// DefaultMaxReadSize is the default maximum byte length read by ReadFile
	// when ReadFileOptions.MaxSize is zero.
	DefaultMaxReadSize int64 = 256 << 20
	// DefaultReadOnlyOver is the default size threshold above which documents
	// are treated as read-only.
	DefaultReadOnlyOver int64 = 20 << 20

	mediaHeaderSize = 12 // RIFF and its format identifier.
)

var (
	// ErrConflict indicates that the target file changed or was replaced since
	// the expected FileStamp was observed.
	ErrConflict = errors.New("workspace: file changed on disk")
	// ErrReadOnly indicates that the target file is read-only and cannot be written.
	ErrReadOnly = errors.New("workspace: read-only file")
)

// FileMediaKind classifies recognized audio/video containers probed by ReadFile.
type FileMediaKind uint8

const (
	FileMediaNone FileMediaKind = iota
	FileMediaVideo
	FileMediaAudio
)

// ReadFileOptions configures Workspace.ReadFile and Backend.ReadFile.
type ReadFileOptions struct {
	// MaxSize limits the bytes read into memory. Zero uses DefaultMaxReadSize
	// (256 MiB) unless HashOnly is true. Negative values return an error.
	// When ProbeMedia is true, recognized audio/video files bypass MaxSize.
	MaxSize int64
	// ReadOnlyOver marks files larger than this threshold as ReadOnly without
	// performing a write-permission probe. Zero disables the threshold.
	ReadOnlyOver int64
	// CheckReadOnly probes write permission on the file when it is not already
	// marked ReadOnly by size, TooLarge, or Media.
	CheckReadOnly bool
	// ProbeMedia inspects the first 12 bytes of files with recognized audio or
	// video extensions before enforcing MaxSize, avoiding reading large media.
	ProbeMedia bool
	// HashOnly streams the file on the backend to compute Size, ModTime, Sum,
	// and Target without returning Data bytes or applying MaxSize.
	HashOnly bool
	// ContentProbe, when set, is given the first ContentProbeSize bytes of a
	// file within MaxSize, or all of a shorter one, before the rest is read.
	// When it returns true ReadFile reads no more and sets Rejected, so a
	// search can pass over binary files without reading them whole. Only the
	// local backend calls it; others read the file as usual.
	ContentProbe func(head []byte) bool
}

// ContentProbeSize is how many leading bytes ReadFileOptions.ContentProbe sees.
const ContentProbeSize = 8 << 10

// FileReadResult holds the bytes and metadata returned by ReadFile.
type FileReadResult struct {
	Data     []byte        // File contents; nil when HashOnly, TooLarge, or Media != FileMediaNone.
	Size     int64         // File size in bytes.
	ModTime  time.Time     // Modification time.
	Sum      [32]byte      // SHA-256 of contents; zero when TooLarge or Media != FileMediaNone.
	Target   string        // Resolved relative target path inside the workspace (empty for external reads).
	ReadOnly bool          // True when read-only by permission, ReadOnlyOver, TooLarge, Media, or external access.
	TooLarge bool          // True when file exceeded MaxSize without matching ProbeMedia.
	Media    FileMediaKind // Recognized audio/video media when ProbeMedia matched.
	Rejected bool          // True when ContentProbe rejected the file; Data is nil and Sum is zero.
	Mode     fs.FileMode   // File mode bits when available from the backend.
}

// FileStat describes metadata for a workspace or external filesystem entry.
type FileStat struct {
	Path      string      // Canonical path for the entry.
	Target    string      // Resolved relative target inside the workspace (empty for external).
	Size      int64       // Size in bytes.
	ModTime   time.Time   // Modification time.
	IsDir     bool        // True if the resolved target is a directory.
	IsRegular bool        // True if the resolved target is a regular file.
	IsSymlink bool        // True if the entry itself is a symbolic link.
	Mode      fs.FileMode // File mode bits.
	ReadOnly  bool        // True if the entry has no write permission or is external read-only.
	Exists    bool        // True if the entry exists (used in StatBatch for missing paths).
}

// FileStamp identifies a regular file's version for change detection and
// optimistic concurrency checks.
type FileStamp struct {
	Size    int64
	ModTime time.Time
	Sum     [32]byte // Zero selects metadata-only comparison in CheckFile.
	Target  string   // Resolved relative target path inside the workspace.
}

// FileCheckState describes how a file compares with a previous FileStamp.
type FileCheckState uint8

const (
	FileUnchanged FileCheckState = iota
	FileModified
	FileDeleted
)

// FileCheckResult reports the comparison state and the current FileStamp
// computed on the backend without transferring file contents over the network.
type FileCheckResult struct {
	State   FileCheckState
	Current FileStamp
}

// WriteFileOptions configures Workspace.WriteFile and Backend.WriteFile.
type WriteFileOptions struct {
	// Perm is the mode used when creating a new file (zero defaults to 0o644).
	// Existing files preserve their permissions and metadata.
	Perm fs.FileMode
	// Force overwrites even when existing file contents do not match expect.
	// Target mismatch, read-only checks, and CreateOnly are still enforced.
	Force bool
	// CreateOnly publishes only if the target does not currently exist.
	CreateOnly bool
	// MaxEditableSize, if positive, rejects overwriting an existing file larger
	// than this threshold with ErrReadOnly (after checking conflicts if !Force).
	MaxEditableSize int64
	// CheckReadOnly rejects overwriting an existing read-only file with ErrReadOnly.
	CheckReadOnly bool
	// ValidateExisting is an optional local commit-time check invoked under the
	// directory lock with the existing file's bytes (when <= MaxEditableSize)
	// before replacing it. Remote backends may ignore this field.
	ValidateExisting func(raw []byte) error
}

// Backend encapsulates workspace filesystem, high-level file I/O, and watch
// operations for both local and remote workspaces.
// Implementations must be safe for concurrent use.
type Backend interface {
	List(ctx context.Context, dir string) ([]Entry, error)
	CreateFile(ctx context.Context, path string) error
	CreateDir(ctx context.Context, path string) error
	Rename(ctx context.Context, from, to string) error
	Move(ctx context.Context, srcs []string, dstDir string) ([]string, error)
	Copy(ctx context.Context, srcs []string, dstDir string) ([]string, error)
	Trash(ctx context.Context, paths []string) error
	Readme(ctx context.Context) string

	ReadFile(ctx context.Context, path string, opts ReadFileOptions) (FileReadResult, error)
	StatFile(ctx context.Context, path string) (FileStat, error)
	StatBatch(ctx context.Context, paths []string) (map[string]FileStat, error)
	CheckFile(ctx context.Context, path string, expect FileStamp) (FileCheckResult, error)
	WriteFile(ctx context.Context, path string, data []byte, expect *FileStamp, opts WriteFileOptions) (FileStamp, error)

	// Watch starts a background subscription delivering batches of changes to fn
	// until ctx is canceled or Close is called. Watch returns once started or
	// with a synchronous error if the subscription could not be established.
	Watch(ctx context.Context, fn func([]Change)) error
	// WatchDirs updates the fallback directory list used when recursive watching degrades.
	WatchDirs(dirs []string)
	// Close stops any active watch subscription and releases backend resources.
	// Close may be called from inside a Watch callback and must be idempotent.
	Close() error
}

// ExternalBackend is optionally implemented by a Backend that supports
// read-only access to files outside the workspace root (for example, remote
// standard library headers opened via LSP go-to-definition).
type ExternalBackend interface {
	ReadExternal(ctx context.Context, path string, opts ReadFileOptions) (FileReadResult, error)
	StatExternal(ctx context.Context, path string) (FileStat, error)
}

// IsMediaExt reports whether ext (case-insensitive, with leading dot) is a
// recognized audio or video container extension.
func IsMediaExt(ext string) bool {
	_, match := mediaFormatForExt(strings.ToLower(ext))
	return match != nil
}

// ProbeMediaHeader inspects the leading bytes of a file with extension ext
// (case-insensitive, with leading dot) and returns its recognized media kind.
func ProbeMediaHeader(ext string, header []byte) FileMediaKind {
	kind, match := mediaFormatForExt(strings.ToLower(ext))
	if match != nil && match(header) {
		return kind
	}
	return FileMediaNone
}

func mediaFormatForExt(lowerExt string) (FileMediaKind, func([]byte) bool) {
	switch lowerExt {
	case ".mp4", ".m4v", ".3gp":
		return FileMediaVideo, hasFTYP
	case ".mov":
		return FileMediaVideo, hasMOV
	case ".webm", ".mkv":
		return FileMediaVideo, func(data []byte) bool { return bytes.HasPrefix(data, []byte("\x1a\x45\xdf\xa3")) }
	case ".avi":
		return FileMediaVideo, func(data []byte) bool { return hasRIFFType(data, "AVI ") }
	case ".ogv":
		return FileMediaVideo, hasOgg
	case ".mp3":
		return FileMediaAudio, func(data []byte) bool {
			return hasID3(data) || len(data) >= 2 && data[0] == 0xff && data[1]&0xe0 == 0xe0
		}
	case ".wav":
		return FileMediaAudio, func(data []byte) bool { return hasRIFFType(data, "WAVE") }
	case ".ogg", ".oga":
		return FileMediaAudio, hasOgg
	case ".flac":
		return FileMediaAudio, func(data []byte) bool { return bytes.HasPrefix(data, []byte("fLaC")) || hasID3(data) }
	case ".m4a", ".m4b":
		return FileMediaAudio, hasFTYP
	case ".aac":
		return FileMediaAudio, func(data []byte) bool {
			return hasID3(data) || len(data) >= 2 && data[0] == 0xff && data[1]&0xf6 == 0xf0
		}
	default:
		return FileMediaNone, nil
	}
}

func hasFTYP(data []byte) bool {
	return len(data) >= 8 && string(data[4:8]) == "ftyp"
}

func hasMOV(data []byte) bool {
	if len(data) < 8 {
		return false
	}
	switch string(data[4:8]) {
	case "ftyp", "moov", "mdat", "wide", "free", "skip":
		return true
	default:
		return false
	}
}

func hasRIFFType(data []byte, format string) bool {
	return len(data) >= mediaHeaderSize && string(data[:4]) == "RIFF" && string(data[8:12]) == format
}

func hasOgg(data []byte) bool {
	return bytes.HasPrefix(data, []byte("OggS"))
}

func hasID3(data []byte) bool {
	return bytes.HasPrefix(data, []byte("ID3"))
}
