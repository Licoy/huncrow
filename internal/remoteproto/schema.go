package remoteproto

import (
	"encoding/hex"
	"fmt"
	"time"
)

// ProtocolVersion is bumped on incompatible wire/RPC schema changes.
const ProtocolVersion = 1

// RPC method and notification names.
const (
	MethodCancelRequest = "$/cancelRequest"

	// Handshake and session control.
	MethodHello    = "hello"
	MethodShutdown = "shutdown"

	// Workspace and filesystem operations.
	MethodWorkspaceOpen  = "workspace/open"
	MethodWorkspaceClose = "workspace/close"
	MethodFSList         = "fs/list"
	MethodFSReadFile     = "fs/readFile"
	MethodFSReadExternal = "fs/readExternal"
	MethodFSStatFile     = "fs/statFile"
	MethodFSStatExternal = "fs/statExternal"
	MethodFSStatBatch    = "fs/statBatch"
	MethodFSCheckFile    = "fs/checkFile"
	MethodFSWriteFile    = "fs/writeFile"
	MethodFSMutate       = "fs/mutate"
	MethodFSReadme       = "fs/readme"

	// Watch subscription operations and notifications.
	MethodWatchStart  = "watch/start"
	MethodWatchStop   = "watch/stop"
	MethodWatchDirs   = "watch/dirs"
	NotifyWatchEvents = "watch/events"

	// Search and file index operations.
	MethodSearchRun     = "search/run"
	NotifySearchResult  = "search/result"
	MethodSearchReplace = "search/replace"
	MethodIndexSnapshot = "index/snapshot"

	// Terminal / PTY operations.
	MethodPTYOpen         = "pty/open"
	MethodPTYResize       = "pty/resize"
	MethodPTYClose        = "pty/close"
	NotifyPTYExit         = "pty/exit"
	MethodTermDetectShell = "term/detectShells"
	MethodTermResolveLink = "term/resolveLink"
	MethodEnvResolve      = "env/resolve"

	// Phase-2-ready extension points (preserved for backward compatibility).
	MethodGitRun           = "git/run"
	MethodGitStatus        = "git/status"
	NotifyGitChanged       = "git/changed"
	MethodLSPStart         = "lsp/start"
	MethodLSPStop          = "lsp/stop"
	MethodFormatRun        = "format/run"
	MethodPortForwardOpen  = "port/forwardOpen"
	MethodPortForwardClose = "port/forwardClose"

	// Phase 2 & Phase 3 Git RPCs and notifications.
	MethodGitVersion              = "git/version"
	MethodGitInspectWorkspace     = "git/inspectWorkspace"
	MethodGitDiscoverRepositories = "git/discoverRepositories"
	MethodGitRunCommand           = "git/runCommand"
	MethodGitReadFile             = "git/readFile"
	MethodGitStat                 = "git/stat"
	MethodGitResolvePath          = "git/resolvePath"
	MethodGitWriteTemp            = "git/writeTemp"
	MethodGitRemove               = "git/remove"
	MethodGitWatchStart           = "git/watchStart"
	MethodGitWatchStop            = "git/watchStop"
	NotifyGitWatchEvent           = "git/watchEvent"

	// Phase 2 & Phase 3 LSP RPCs and notifications.
	MethodLSPLookCommand    = "lsp/lookCommand"
	MethodLSPFindServerRoot = "lsp/findServerRoot"
	MethodLSPKill           = "lsp/kill"
	MethodLSPReadTargetFile = "lsp/readTargetFile"
	NotifyLSPStderr         = "lsp/stderr"
	NotifyLSPExit           = "lsp/exit"

	// Phase 2 Format RPCs.
	MethodFormatLook = "format/look"

	// Phase 3 ACP RPCs and notifications.
	MethodACPLookCommand = "acp/lookCommand"
	MethodACPStart       = "acp/start"
	MethodACPKill        = "acp/kill"
	NotifyACPStderr      = "acp/stderr"
	NotifyACPExit        = "acp/exit"

	// Phase 3 Port Forwarding RPCs.
	MethodPortForwardDial          = "portForward/dial"
	MethodPortForwardListListening = "portForward/listListening"
)

// SHA256 encodes a 32-byte SHA-256 digest as a compact 64-char hex string in JSON.
// The zero digest marshals as an empty string.
type SHA256 [32]byte

// IsZero reports whether the digest is all zero bytes.
func (s SHA256) IsZero() bool {
	return s == (SHA256{})
}

func (s SHA256) MarshalText() ([]byte, error) {
	if s.IsZero() {
		return nil, nil
	}
	dst := make([]byte, hex.EncodedLen(len(s)))
	hex.Encode(dst, s[:])
	return dst, nil
}

func (s *SHA256) UnmarshalText(text []byte) error {
	if len(text) == 0 {
		*s = SHA256{}
		return nil
	}
	if hex.DecodedLen(len(text)) != len(s) {
		return fmt.Errorf("remoteproto: invalid SHA-256 hex length %d", len(text))
	}
	var out SHA256
	if _, err := hex.Decode(out[:], text); err != nil {
		return fmt.Errorf("remoteproto: invalid SHA-256 hex: %w", err)
	}
	*s = out
	return nil
}

// --- Handshake DTOs ---

type HelloParams struct {
	ProtocolVersion int    `json:"protocolVersion"`
	AppVersion      string `json:"appVersion"`
	Token           string `json:"token,omitempty"`
	ClientID        string `json:"clientId,omitempty"`
}

type HelloResult struct {
	ProtocolVersion int    `json:"protocolVersion"`
	ServerVersion   string `json:"serverVersion"`
	OS              string `json:"os"`
	Arch            string `json:"arch"`
	HomeDir         string `json:"homeDir"`
	PID             int    `json:"pid"`
	DaemonID        string `json:"daemonId"`
}

// --- Workspace & Filesystem DTOs ---

type WorkspaceOpenParams struct {
	Root       string   `json:"root"`
	Exclude    []string `json:"exclude,omitempty"`
	Restricted bool     `json:"restricted,omitempty"`
}

type WorkspaceOpenResult struct {
	WorkspaceID string `json:"workspaceId"`
	Root        string `json:"root"`
	Restricted  bool   `json:"restricted,omitempty"`
}

type WorkspaceCloseParams struct {
	WorkspaceID string `json:"workspaceId"`
}

type FSEntry struct {
	Name      string    `json:"name"`
	Path      string    `json:"path"`
	IsDir     bool      `json:"isDir,omitempty"`
	IsSymlink bool      `json:"isSymlink,omitempty"`
	Outside   bool      `json:"outside,omitempty"`
	Size      int64     `json:"size,omitempty"`
	ModTime   time.Time `json:"modTime,omitempty"`
}

type ListParams struct {
	WorkspaceID string `json:"workspaceId"`
	Dir         string `json:"dir"`
}

type ListResult struct {
	Entries []FSEntry `json:"entries"`
}

type FileStampDTO struct {
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
	Sum     SHA256    `json:"sum,omitempty"`
	Target  string    `json:"target,omitempty"`
}

type ReadFileParams struct {
	WorkspaceID   string `json:"workspaceId,omitempty"`
	Path          string `json:"path"`
	MaxSize       int64  `json:"maxSize,omitempty"`
	ReadOnlyOver  int64  `json:"readOnlyOver,omitempty"`
	AllowExternal bool   `json:"allowExternal,omitempty"`
}

type ReadFileResult struct {
	Data      []byte       `json:"data,omitempty"`
	Stamp     FileStampDTO `json:"stamp"`
	ReadOnly  bool         `json:"readOnly,omitempty"`
	TooLarge  bool         `json:"tooLarge,omitempty"`
	MediaKind string       `json:"mediaKind,omitempty"`
	Mode      uint32       `json:"mode,omitempty"`
}

type StatFileParams struct {
	WorkspaceID   string `json:"workspaceId,omitempty"`
	Path          string `json:"path"`
	IncludeSum    bool   `json:"includeSum,omitempty"`
	AllowExternal bool   `json:"allowExternal,omitempty"`
}

type StatFileResult struct {
	Exists    bool         `json:"exists"`
	IsDir     bool         `json:"isDir,omitempty"`
	IsRegular bool         `json:"isRegular,omitempty"`
	IsSymlink bool         `json:"isSymlink,omitempty"`
	Mode      uint32       `json:"mode,omitempty"`
	ReadOnly  bool         `json:"readOnly,omitempty"`
	Stamp     FileStampDTO `json:"stamp,omitempty"`
}

type StatBatchParams struct {
	WorkspaceID string   `json:"workspaceId"`
	Paths       []string `json:"paths"`
	IncludeSum  bool     `json:"includeSum,omitempty"`
}

type StatBatchResult struct {
	Files map[string]StatFileResult `json:"files"`
}

// FileCheckState mirrors document.State over the wire.
type FileCheckState string

const (
	FileUnchanged FileCheckState = "unchanged"
	FileModified  FileCheckState = "modified"
	FileDeleted   FileCheckState = "deleted"
)

type CheckFileParams struct {
	WorkspaceID  string       `json:"workspaceId"`
	Path         string       `json:"path"`
	Expect       FileStampDTO `json:"expect"`
	ReadOnlyOver int64        `json:"readOnlyOver,omitempty"`
}

type CheckFileResult struct {
	State   FileCheckState `json:"state"`
	Current *FileStampDTO  `json:"current,omitempty"`
}

type WriteFileParams struct {
	WorkspaceID  string        `json:"workspaceId"`
	Path         string        `json:"path"`
	Data         []byte        `json:"data"`
	Expect       *FileStampDTO `json:"expect,omitempty"`
	Force        bool          `json:"force,omitempty"`
	Recreate     bool          `json:"recreate,omitempty"`
	Mode         uint32        `json:"mode,omitempty"`
	ReadOnlyOver int64         `json:"readOnlyOver,omitempty"`
}

type WriteFileResult struct {
	Stamp FileStampDTO `json:"stamp"`
}

type MutateOp string

const (
	MutateCreateFile MutateOp = "createFile"
	MutateCreateDir  MutateOp = "createDir"
	MutateRename     MutateOp = "rename"
	MutateMove       MutateOp = "move"
	MutateCopy       MutateOp = "copy"
	MutateRemove     MutateOp = "remove"
)

type MutateParams struct {
	WorkspaceID string   `json:"workspaceId"`
	Op          MutateOp `json:"op"`
	Path        string   `json:"path,omitempty"`
	From        string   `json:"from,omitempty"`
	To          string   `json:"to,omitempty"`
	Sources     []string `json:"sources,omitempty"`
	DstDir      string   `json:"dstDir,omitempty"`
	Permanent   bool     `json:"permanent,omitempty"`
}

type MutateResult struct {
	Paths []string `json:"paths,omitempty"`
}

type ReadmeParams struct {
	WorkspaceID string `json:"workspaceId"`
}

type ReadmeResult struct {
	Path string `json:"path,omitempty"`
}

// --- Watch DTOs ---

type WatchOp string

const (
	WatchCreated  WatchOp = "created"
	WatchModified WatchOp = "modified"
	WatchRemoved  WatchOp = "removed"
	WatchRenamed  WatchOp = "renamed"
	WatchHint     WatchOp = "hint"
	WatchDegraded WatchOp = "degraded"
)

type WatchStartParams struct {
	WorkspaceID string   `json:"workspaceId"`
	WatchID     string   `json:"watchId,omitempty"`
	Dirs        []string `json:"dirs,omitempty"`
}

type WatchStartResult struct {
	WatchID string `json:"watchId"`
}

type WatchStopParams struct {
	WorkspaceID string `json:"workspaceId"`
	WatchID     string `json:"watchId,omitempty"`
}

type WatchDirsParams struct {
	WorkspaceID string   `json:"workspaceId"`
	Dirs        []string `json:"dirs"`
}

type WatchEventDTO struct {
	Path    string  `json:"path"`
	Op      WatchOp `json:"op"`
	OldPath string  `json:"oldPath,omitempty"`
	IsDir   bool    `json:"isDir,omitempty"`
}

type WatchEventNotification struct {
	WorkspaceID string          `json:"workspaceId"`
	WatchID     string          `json:"watchId,omitempty"`
	Events      []WatchEventDTO `json:"events"`
}

// --- Search & Index DTOs ---

type SearchRunParams struct {
	WorkspaceID    string            `json:"workspaceId"`
	SearchID       string            `json:"searchId,omitempty"`
	Pattern        string            `json:"pattern"`
	Regex          bool              `json:"regex,omitempty"`
	CaseSensitive  bool              `json:"caseSensitive,omitempty"`
	WholeWord      bool              `json:"wholeWord,omitempty"`
	Include        []string          `json:"include,omitempty"`
	Exclude        []string          `json:"exclude,omitempty"`
	UseIgnoreFiles bool              `json:"useIgnoreFiles,omitempty"`
	MaxResults     int               `json:"maxResults,omitempty"`
	MaxFileSize    int64             `json:"maxFileSize,omitempty"`
	WorkspaceOnly  bool              `json:"workspaceOnly,omitempty"`
	Overlay        map[string]string `json:"overlay,omitempty"`
}

type SearchMatchDTO struct {
	Line       int    `json:"line"`
	Col        int    `json:"col"`
	Len        int    `json:"len"`
	Preview    string `json:"preview"`
	PreviewCol int    `json:"previewCol"`
}

type SearchResultNotification struct {
	WorkspaceID string           `json:"workspaceId"`
	SearchID    string           `json:"searchId,omitempty"`
	Path        string           `json:"path"`
	Matches     []SearchMatchDTO `json:"matches"`
	Stamp       FileStampDTO     `json:"stamp,omitempty"`
}

type SearchSummaryResult struct {
	Files      int   `json:"files"`
	Matches    int   `json:"matches"`
	Searched   int   `json:"searched"`
	Skipped    int   `json:"skipped,omitempty"`
	Truncated  bool  `json:"truncated,omitempty"`
	DurationMs int64 `json:"durationMs"`
}

type SearchReplaceTargetDTO struct {
	Path  string       `json:"path"`
	Stamp FileStampDTO `json:"stamp"`
}

type SearchReplaceParams struct {
	WorkspaceID   string                   `json:"workspaceId"`
	Pattern       string                   `json:"pattern"`
	Regex         bool                     `json:"regex,omitempty"`
	CaseSensitive bool                     `json:"caseSensitive,omitempty"`
	WholeWord     bool                     `json:"wholeWord,omitempty"`
	MaxFileSize   int64                    `json:"maxFileSize,omitempty"`
	Replacement   string                   `json:"replacement"`
	Targets       []SearchReplaceTargetDTO `json:"targets"`
}

type SearchSkippedDTO struct {
	Path   string    `json:"path"`
	Code   ErrorCode `json:"code"`
	Reason string    `json:"reason"`
}

type SearchReplaceResult struct {
	Files        int                `json:"files"`
	Replacements int                `json:"replacements"`
	Skipped      []SearchSkippedDTO `json:"skipped,omitempty"`
}

type IndexSnapshotParams struct {
	WorkspaceID    string   `json:"workspaceId"`
	Exclude        []string `json:"exclude,omitempty"`
	UseIgnoreFiles bool     `json:"useIgnoreFiles,omitempty"`
	WorkspaceOnly  bool     `json:"workspaceOnly,omitempty"`
	MaxFiles       int      `json:"maxFiles,omitempty"`
}

type IndexSnapshotResult struct {
	Root      string   `json:"root"`
	Files     []string `json:"files"`
	Truncated bool     `json:"truncated,omitempty"`
}

// --- PTY & Terminal DTOs ---

type PTYOpenParams struct {
	WorkspaceID string            `json:"workspaceId,omitempty"`
	PTYID       string            `json:"ptyId,omitempty"`
	StreamID    uint32            `json:"streamId"`
	Dir         string            `json:"dir,omitempty"`
	Shell       string            `json:"shell,omitempty"`
	Args        []string          `json:"args,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Cols        uint16            `json:"cols,omitempty"`
	Rows        uint16            `json:"rows,omitempty"`
	CellWidth   uint16            `json:"cellWidth,omitempty"`
	CellHeight  uint16            `json:"cellHeight,omitempty"`
	Version     string            `json:"version,omitempty"`
}

type PTYOpenResult struct {
	PTYID      string `json:"ptyId"`
	PID        int    `json:"pid"`
	Shell      string `json:"shell"`
	Reattached bool   `json:"reattached,omitempty"`
}

type PTYResizeParams struct {
	PTYID      string `json:"ptyId"`
	Cols       uint16 `json:"cols"`
	Rows       uint16 `json:"rows"`
	CellWidth  uint16 `json:"cellWidth,omitempty"`
	CellHeight uint16 `json:"cellHeight,omitempty"`
}

type PTYCloseParams struct {
	PTYID string `json:"ptyId"`
}

type PTYExitNotification struct {
	PTYID    string `json:"ptyId"`
	ExitCode int    `json:"exitCode"`
	Signal   string `json:"signal,omitempty"`
	Error    string `json:"error,omitempty"`
}

type ShellInfoDTO struct {
	ID   string   `json:"id"`
	Name string   `json:"name"`
	Path string   `json:"path"`
	Args []string `json:"args,omitempty"`
}

type DetectShellsParams struct {
	WorkspaceID string `json:"workspaceId,omitempty"`
}

type DetectShellsResult struct {
	Shells []ShellInfoDTO `json:"shells"`
}

type ResolveLinkParams struct {
	WorkspaceID string   `json:"workspaceId,omitempty"`
	Link        string   `json:"link"`
	Cwd         string   `json:"cwd,omitempty"`
	Roots       []string `json:"roots,omitempty"`
}

type ResolveLinkResult struct {
	Found  bool   `json:"found"`
	Path   string `json:"path,omitempty"`
	Line   int    `json:"line,omitempty"`
	Column int    `json:"column,omitempty"`
	IsDir  bool   `json:"isDir,omitempty"`
}

type EnvResolveParams struct {
	WorkspaceID string `json:"workspaceId,omitempty"`
	TimeoutMs   int    `json:"timeoutMs,omitempty"`
}

type EnvResolveResult struct {
	Env []string `json:"env"`
}

// --- Phase-2-ready Extension DTOs ---

type GitRunParams struct {
	WorkspaceID string            `json:"workspaceId"`
	Dir         string            `json:"dir,omitempty"`
	Args        []string          `json:"args"`
	Stdin       []byte            `json:"stdin,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
}

type GitRunResult struct {
	Stdout   []byte `json:"stdout,omitempty"`
	Stderr   []byte `json:"stderr,omitempty"`
	ExitCode int    `json:"exitCode"`
}

type GitStatusParams struct {
	WorkspaceID string `json:"workspaceId"`
	Dir         string `json:"dir,omitempty"`
}

type GitStatusResult struct {
	Branch   string   `json:"branch,omitempty"`
	Dirty    bool     `json:"dirty,omitempty"`
	Modified []string `json:"modified,omitempty"`
}

type GitChangedNotification struct {
	WorkspaceID string `json:"workspaceId"`
	RepoRoot    string `json:"repoRoot"`
	Kind        string `json:"kind,omitempty"`
}

type LSPStartParams struct {
	WorkspaceID string            `json:"workspaceId"`
	Language    string            `json:"language"`
	Command     string            `json:"command"`
	Args        []string          `json:"args,omitempty"`
	Dir         string            `json:"dir,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	EnvList     []string          `json:"envList,omitempty"`
	StreamID    uint32            `json:"streamId"`
}

type LSPStartResult struct {
	ServerID string `json:"serverId"`
	PID      int    `json:"pid"`
}

type LSPStopParams struct {
	ServerID string `json:"serverId"`
}

type FormatRunParams struct {
	WorkspaceID  string            `json:"workspaceId"`
	Command      string            `json:"command,omitempty"`
	Args         []string          `json:"args,omitempty"`
	Dir          string            `json:"dir,omitempty"`
	Stdin        []byte            `json:"stdin,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
	Name         string            `json:"name,omitempty"`
	Formatter    *FormatterDTO     `json:"formatter,omitempty"`
	Path         string            `json:"path,omitempty"`
	Workspace    string            `json:"workspace,omitempty"`
	Text         string            `json:"text,omitempty"`
	TabSize      int               `json:"tabSize,omitempty"`
	InsertSpaces bool              `json:"insertSpaces,omitempty"`
	EnvList      []string          `json:"envList,omitempty"`
}

type FormatRunResult struct {
	Stdout      []byte `json:"stdout,omitempty"`
	Stderr      []byte `json:"stderr,omitempty"`
	ExitCode    int    `json:"exitCode"`
	Text        string `json:"text,omitempty"`
	Error       string `json:"error,omitempty"`
	EmptyOutput bool   `json:"emptyOutput,omitempty"`
}

type PortForwardOpenParams struct {
	RemoteHost string `json:"remoteHost,omitempty"`
	RemotePort uint16 `json:"remotePort"`
	StreamID   uint32 `json:"streamId"`
}

type PortForwardOpenResult struct {
	ForwardID string `json:"forwardId"`
}

type PortForwardCloseParams struct {
	ForwardID string `json:"forwardId"`
}

// --- Phase 2 & 3 Git DTOs ---

type GitVersionParams struct {
	WorkspaceID string `json:"workspaceId,omitempty"`
}

type GitVersionResult struct {
	Version string `json:"version"`
	Path    string `json:"path,omitempty"`
}

type GitDirectoryIdentityDTO struct {
	Path string    `json:"path"`
	File [2]uint64 `json:"file"`
}

type GitWorkspaceIdentityDTO struct {
	Workspace       GitDirectoryIdentityDTO `json:"workspace"`
	Worktree        GitDirectoryIdentityDTO `json:"worktree"`
	GitDir          GitDirectoryIdentityDTO `json:"gitDir"`
	CommonDir       GitDirectoryIdentityDTO `json:"commonDir"`
	RemoteAuthority string                  `json:"remoteAuthority,omitempty"`
}

type GitInspectWorkspaceParams struct {
	WorkspaceID string `json:"workspaceId,omitempty"`
	Path        string `json:"path"`
}

type GitInspectWorkspaceResult struct {
	Identity GitWorkspaceIdentityDTO `json:"identity"`
}

type GitDiscoverOptionsDTO struct {
	MaxDepth   int      `json:"maxDepth,omitempty"`
	Submodules bool     `json:"submodules,omitempty"`
	Ignored    []string `json:"ignored,omitempty"`
	Limit      int      `json:"limit,omitempty"`
}

type GitDiscoveredRepoDTO struct {
	Kind         int                     `json:"kind"`
	Root         string                  `json:"root"`
	Rel          string                  `json:"rel"`
	Parent       string                  `json:"parent,omitempty"`
	Name         string                  `json:"name,omitempty"`
	Initialized  bool                    `json:"initialized,omitempty"`
	NeedsConsent bool                    `json:"needsConsent,omitempty"`
	Identity     GitWorkspaceIdentityDTO `json:"identity"`
}

type GitDiscoverRepositoriesParams struct {
	WorkspaceID string                  `json:"workspaceId,omitempty"`
	Trusted     GitWorkspaceIdentityDTO `json:"trusted"`
	Options     GitDiscoverOptionsDTO   `json:"options,omitempty"`
}

type GitDiscoverRepositoriesResult struct {
	Repos     []GitDiscoveredRepoDTO `json:"repos"`
	Truncated bool                   `json:"truncated,omitempty"`
}

type GitRunCommandParams struct {
	WorkspaceID string   `json:"workspaceId,omitempty"`
	Dir         string   `json:"dir"`
	Args        []string `json:"args"`
	Env         []string `json:"env,omitempty"`
	Stdin       []byte   `json:"stdin,omitempty"`
}

type GitRunCommandResult struct {
	Stdout   []byte `json:"stdout,omitempty"`
	Stderr   []byte `json:"stderr,omitempty"`
	ExitCode int    `json:"exitCode"`
}

type GitReadFileParams struct {
	WorkspaceID string `json:"workspaceId,omitempty"`
	Path        string `json:"path"`
	MaxSize     int64  `json:"maxSize,omitempty"`
}

type GitReadFileResult struct {
	Data []byte `json:"data,omitempty"`
}

type GitStatParams struct {
	WorkspaceID string `json:"workspaceId,omitempty"`
	Path        string `json:"path"`
}

type GitStatResult struct {
	Exists    bool  `json:"exists"`
	IsDir     bool  `json:"isDir,omitempty"`
	IsRegular bool  `json:"isRegular,omitempty"`
	Size      int64 `json:"size,omitempty"`
}

type GitResolvePathParams struct {
	WorkspaceID string `json:"workspaceId,omitempty"`
	Path        string `json:"path"`
}

type GitResolvePathResult struct {
	Path string `json:"path"`
}

type GitWriteTempParams struct {
	WorkspaceID string `json:"workspaceId,omitempty"`
	Dir         string `json:"dir,omitempty"`
	Pattern     string `json:"pattern,omitempty"`
	Data        []byte `json:"data,omitempty"`
}

type GitWriteTempResult struct {
	Path string `json:"path"`
}

type GitRemoveParams struct {
	WorkspaceID string `json:"workspaceId,omitempty"`
	Path        string `json:"path"`
}

type GitWatchStartParams struct {
	WorkspaceID string `json:"workspaceId,omitempty"`
	GitDir      string `json:"gitDir"`
	WatchID     string `json:"watchId,omitempty"`
}

type GitWatchStartResult struct {
	WatchID string `json:"watchId"`
}

type GitWatchStopParams struct {
	WatchID string `json:"watchId"`
}

type GitWatchEventNotification struct {
	WorkspaceID string   `json:"workspaceId,omitempty"`
	WatchID     string   `json:"watchId"`
	GitDir      string   `json:"gitDir"`
	Paths       []string `json:"paths,omitempty"`
}

// --- Phase 2 & 3 LSP DTOs ---

type LSPLookCommandParams struct {
	WorkspaceID string   `json:"workspaceId,omitempty"`
	Command     string   `json:"command"`
	Env         []string `json:"env,omitempty"`
}

type LSPLookCommandResult struct {
	Path string `json:"path"`
}

type LSPFindServerRootParams struct {
	WorkspaceID   string   `json:"workspaceId,omitempty"`
	WorkspaceRoot string   `json:"workspaceRoot"`
	FilePath      string   `json:"filePath,omitempty"`
	Markers       []string `json:"markers,omitempty"`
}

type LSPFindServerRootResult struct {
	Root string `json:"root"`
}

type LSPKillParams struct {
	ServerID string `json:"serverId"`
}

type LSPReadTargetFileParams struct {
	WorkspaceID string `json:"workspaceId,omitempty"`
	Path        string `json:"path"`
	MaxSize     int64  `json:"maxSize,omitempty"`
}

type LSPReadTargetFileResult struct {
	Data []byte `json:"data,omitempty"`
}

type LSPStderrNotification struct {
	ServerID string `json:"serverId"`
	Data     string `json:"data"`
}

type LSPExitNotification struct {
	ServerID string `json:"serverId"`
	ExitCode int    `json:"exitCode"`
	Signal   string `json:"signal,omitempty"`
	Error    string `json:"error,omitempty"`
}

// --- Phase 2 Format DTOs ---

type FormatterDTO struct {
	Command   []string          `json:"command"`
	Languages []string          `json:"languages,omitempty"`
	FileTypes []string          `json:"fileTypes,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	Input     string            `json:"input,omitempty"`
	Disabled  bool              `json:"disabled,omitempty"`
}

type FormatLookParams struct {
	WorkspaceID string       `json:"workspaceId,omitempty"`
	Workspace   string       `json:"workspace,omitempty"`
	Formatter   FormatterDTO `json:"formatter"`
	Env         []string     `json:"env,omitempty"`
}

type FormatLookResult struct {
	Path string `json:"path"`
}

// --- Phase 3 ACP DTOs ---

type ACPLookCommandParams struct {
	WorkspaceID string   `json:"workspaceId,omitempty"`
	Command     string   `json:"command"`
	Env         []string `json:"env,omitempty"`
}

type ACPLookCommandResult struct {
	Path string `json:"path"`
}

type ACPStartParams struct {
	WorkspaceID string            `json:"workspaceId,omitempty"`
	Command     string            `json:"command"`
	Args        []string          `json:"args,omitempty"`
	Dir         string            `json:"dir,omitempty"`
	Env         []string          `json:"env,omitempty"`
	EnvMap      map[string]string `json:"envMap,omitempty"`
	StreamID    uint32            `json:"streamId"`
}

type ACPStartResult struct {
	ProcessID string `json:"processId"`
	PID       int    `json:"pid"`
}

type ACPKillParams struct {
	ProcessID string `json:"processId"`
}

type ACPStderrNotification struct {
	ProcessID string `json:"processId"`
	Data      string `json:"data"`
}

type ACPExitNotification struct {
	ProcessID string `json:"processId"`
	ExitCode  int    `json:"exitCode"`
	Signal    string `json:"signal,omitempty"`
	Error     string `json:"error,omitempty"`
}

// --- Phase 3 Port Forwarding DTOs ---

type PortForwardDialParams struct {
	Host     string `json:"host,omitempty"`
	Port     uint16 `json:"port"`
	StreamID uint32 `json:"streamId"`
}

type PortForwardDialResult struct {
	ForwardID  string `json:"forwardId"`
	RemoteAddr string `json:"remoteAddr"`
}

type PortForwardListListeningParams struct{}

type ListeningPortDTO struct {
	Host     string `json:"host"`
	Port     uint16 `json:"port"`
	Protocol string `json:"protocol"`
}

type PortForwardListListeningResult struct {
	Ports []ListeningPortDTO `json:"ports"`
}
