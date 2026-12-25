package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
	mygomd "github.com/egoist/mygo/ui/markdown"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// aiChatStatus is the lifecycle state of an AI conversation.
type aiChatStatus int

const (
	aiChatIdle aiChatStatus = iota
	aiChatConnecting
	aiChatReady
	aiChatRunning
	aiChatAuthRequired
	aiChatError
	aiChatDisconnected
)

// aiMarkdownEntryCache caches the last rendered entry revision and markdown
// options for a single transcript entry so streaming rebuilds only changed entries.
type aiMarkdownEntryCache struct {
	rev       uint64
	text      string
	streaming bool
	opts      *mygomd.Options
}

// aiTurnError records a failed prompt turn shown inline as a dismissible danger
// banner in the timeline (with Retry on the latest turn).
type aiTurnError struct {
	id       uint64
	afterIdx int
	message  string
	blocks   []acp.ContentBlock
}

// aiOptionUpdate pairs an ACP option ID with a target value to apply.
type aiOptionUpdate struct {
	OptionID string
	Value    string
}

// aiWorkingQuietDelay is how long streaming agent text may stop growing before
// the timeline displays the "Working…" spinner again.
const aiWorkingQuietDelay = 800 * time.Millisecond

// aiChatSession holds everything about one conversation of a window, whether it
// is showing in the panel or running in the background. A session is live while
// aiChatState owns it; the result of any request made for it is dropped once it
// is not, so nothing one conversation asked for reaches another.
type aiChatSession struct {
	agent agents.Agent
	// svc is the service the conversation was opened on, and ctx, which ends
	// when the conversation closes, bounds each of its requests.
	svc    *agents.Service
	ctx    context.Context
	cancel context.CancelFunc
	// pending buffers updates and permissions that arrive before Open/Resume
	// delivers ChatInfo to the UI thread.
	pending map[agents.ChatID]*agents.Transcript
	// draft and refs keep the composer's content while in the background.
	draft string
	refs  []agents.Ref

	// queue holds the messages to send after the running turn; see
	// ai_chat_queue.go. sendNext is the one the running turn is being stopped
	// for. stopped and turnDenied tell how that turn is ending.
	queue        []aiPendingPrompt
	queuePaused  bool
	sendNext     uint64
	lastPromptID uint64
	stopped      bool
	turnDenied   bool

	promptCancel        context.CancelFunc
	preparing           *aiPendingPrompt
	info                agents.ChatInfo
	transcript          *agents.Transcript
	status              aiChatStatus
	errMsg              string
	authErr             *agents.AuthRequiredError
	authBusy            bool
	authNotice          string
	authErrMsg          string
	sentCount           int
	firstPrompt         string
	planExpanded        bool
	applyDefaults       bool
	fullAccessDismissed bool
	approvalOnlyChanges bool
	// excludeEditorContext disables attaching the implicit editor context on
	// send for this session only; replaced whenever a new session starts.
	excludeEditorContext bool
	expandedThoughts     map[int]*bool
	expandedTools        map[string]bool
	permResponding       map[agents.PermissionID]bool
	permFocused          map[agents.PermissionID]bool
	permHandles          map[agents.PermissionID]*ui.Handle
	optSeq               map[string]uint64
	optInFlight          map[string]string
	turnErrors           []aiTurnError
	nextTurnErrID        uint64
	lastTextN            int
	lastTextLen          int
	lastTextAt           time.Time
	scroll               ui.ScrollState
	autoScroll           bool
	wantScrollBottom     bool
	lastScrollRev        uint64
	lastScrollY          float32
	lastScrollMaxY       float32
	mdCache              map[int]*aiMarkdownEntryCache
	mermaidID            uint64
}

func (c *aiChatSession) isProvider() bool {
	return c != nil && c.agent.ProviderID != ""
}

func (c *aiChatSession) running() bool {
	return c != nil && c.status == aiChatRunning
}

// beginPrompt starts a turn and returns its context, which exists before the
// references are prepared so that Stop works before Service.Prompt is entered.
func (c *aiChatSession) beginPrompt(parent context.Context) context.Context {
	c.resetWorkingTracking()
	c.status = aiChatRunning
	c.sendNext, c.stopped, c.turnDenied = 0, false, false
	c.transcript.Begin()
	c.autoScroll = true
	c.wantScrollBottom = true
	ctx, cancel := context.WithCancel(parent)
	c.promptCancel = cancel
	return ctx
}

func (c *aiChatSession) endPrompt(stop acp.StopReason, err error) {
	if c.promptCancel != nil {
		c.promptCancel()
		c.promptCancel = nil
	}
	c.preparing = nil
	c.transcript.End(stop, err)
	clear(c.permResponding)
	clear(c.permFocused)
	clear(c.permHandles)
	c.status = aiChatReady
	c.resetWorkingTracking()
}

var nextAIChatMermaidID atomic.Uint64

func (c *aiChatSession) mermaidScopeID() uint64 {
	if c == nil {
		return 0
	}
	if c.mermaidID == 0 {
		c.mermaidID = nextAIChatMermaidID.Add(1)
	}
	return c.mermaidID
}

// updateAIAutoScroll updates autoScroll based on the committed scroll position
// and reports whether this frame should pin scroll.Y to the bottom. Only an
// explicit upward scroll (scrollY decreasing while above the bottom threshold)
// disables autoScroll; content growth increasing maxY never cancels it.
func (c *aiChatSession) updateAutoScroll(rev uint64, running bool) (pinBottom bool) {
	y, maxY := c.scroll.Y, c.scroll.MaxY
	validY := y < math.MaxFloat32/2
	nearBottom := maxY <= 0 || (validY && y >= maxY-theme.AIScrollBottomMargin)

	if validY {
		if c.autoScroll {
			if !c.wantScrollBottom && !nearBottom && y < c.lastScrollY-theme.Space1 {
				c.autoScroll = false
			}
		} else if nearBottom && maxY > 0 {
			c.autoScroll = true
		}
	}

	grew := maxY > c.lastScrollMaxY+theme.Space1
	revChanged := rev != c.lastScrollRev
	shouldPin := c.wantScrollBottom || (c.autoScroll && (revChanged || (grew && (running || !nearBottom))))

	if validY {
		c.lastScrollY = y
	}
	c.lastScrollMaxY = maxY
	c.lastScrollRev = rev
	if shouldPin {
		c.wantScrollBottom = false
		c.autoScroll = true
		return true
	}
	return false
}

func newAIChatSession(agent agents.Agent) *aiChatSession {
	return &aiChatSession{
		agent:            agent,
		transcript:       &agents.Transcript{},
		status:           aiChatConnecting,
		planExpanded:     true,
		expandedThoughts: make(map[int]*bool),
		expandedTools:    make(map[string]bool),
		permResponding:   make(map[agents.PermissionID]bool),
		permFocused:      make(map[agents.PermissionID]bool),
		permHandles:      make(map[agents.PermissionID]*ui.Handle),
		optSeq:           make(map[string]uint64),
		optInFlight:      make(map[string]string),
		autoScroll:       true,
		mdCache:          make(map[int]*aiMarkdownEntryCache),
		mermaidID:        nextAIChatMermaidID.Add(1),
	}
}

// resetWorkingTracking clears streaming-text quiet tracking between turns.
func (c *aiChatSession) resetWorkingTracking() {
	c.lastTextN = 0
	c.lastTextLen = 0
	c.lastTextAt = time.Time{}
}

// workingIndicator reports whether a running turn should display the "Working…"
// spinner at the end of the timeline, and when to recheck via c.After if agent
// text is currently streaming and might go quiet after aiWorkingQuietDelay.
func (c *aiChatSession) workingIndicator(now time.Time) (working bool, wait time.Duration) {
	if c == nil || c.status != aiChatRunning || c.transcript == nil || !c.transcript.Running {
		return false, 0
	}
	entries := c.transcript.Entries
	n := len(entries)
	if n == 0 || entries[n-1].Kind != agents.EntryAgent || strings.TrimSpace(entries[n-1].Text) == "" {
		return true, 0
	}
	l := len(entries[n-1].Text)
	if n != c.lastTextN || l != c.lastTextLen {
		c.lastTextN, c.lastTextLen, c.lastTextAt = n, l, now
	}
	if wait = c.lastTextAt.Add(aiWorkingQuietDelay).Sub(now); wait > 0 {
		return false, wait
	}
	return true, 0
}

// addTurnError appends a dismissible error banner anchored at the current end
// of the transcript.
func (c *aiChatSession) addTurnError(message string, blocks []acp.ContentBlock) {
	if c == nil || message == "" {
		return
	}
	c.nextTurnErrID++
	after := 0
	if c.transcript != nil {
		after = len(c.transcript.Entries)
	}
	c.turnErrors = append(c.turnErrors, aiTurnError{
		id:       c.nextTurnErrID,
		afterIdx: after,
		message:  message,
		blocks:   slices.Clone(blocks),
	})
}

// dismissTurnError removes the error banner with id.
func (c *aiChatSession) dismissTurnError(id uint64) {
	if c == nil {
		return
	}
	c.turnErrors = slices.DeleteFunc(c.turnErrors, func(e aiTurnError) bool {
		return e.id == id
	})
}

// isRetryableTurnError reports whether turnErrors[idx] sits at the very end of
// the timeline and carries prompt blocks to retry.
func (c *aiChatSession) isRetryableTurnError(idx int) bool {
	if c == nil || idx < 0 || idx != len(c.turnErrors)-1 {
		return false
	}
	e := c.turnErrors[idx]
	if len(e.blocks) == 0 {
		return false
	}
	n := 0
	if c.transcript != nil {
		n = len(c.transcript.Entries)
	}
	return e.afterIdx >= n
}

// beginOptionChange optimistically updates optionID to value in the session's
// transcript and returns a sequence token and previous value for reconciliation.
func (c *aiChatSession) beginOptionChange(optionID, value string) (seq uint64, prev string, ok bool) {
	if c == nil || c.transcript == nil || optionID == "" {
		return 0, "", false
	}
	updated, prevVal, found := setAIOptionCurrent(c.transcript.Options, optionID, value)
	if !found {
		return 0, "", false
	}
	if c.optSeq == nil {
		c.optSeq = make(map[string]uint64)
	}
	if c.optInFlight == nil {
		c.optInFlight = make(map[string]string)
	}
	c.optSeq[optionID]++
	seq = c.optSeq[optionID]
	c.optInFlight[optionID] = value
	c.transcript.SetOptions(updated)
	return seq, prevVal, true
}

// finishOptionSuccess applies the server's updated option list when seq is still
// the latest change for optionID, preserving any other concurrent optimistic changes.
func (c *aiChatSession) finishOptionSuccess(optionID string, seq uint64, opts []acp.ConfigOption) bool {
	if c == nil || c.transcript == nil || c.optSeq[optionID] != seq {
		return false
	}
	delete(c.optInFlight, optionID)
	merged := slices.Clone(opts)
	for id, val := range c.optInFlight {
		if next, _, ok := setAIOptionCurrent(merged, id, val); ok {
			merged = next
		}
	}
	c.transcript.SetOptions(merged)
	return true
}

// finishOptionError rolls back optionID to prev when seq is still the latest
// change for optionID and no newer value replaced failedValue.
func (c *aiChatSession) finishOptionError(optionID string, seq uint64, failedValue, prev string) bool {
	if c == nil || c.transcript == nil || c.optSeq[optionID] != seq {
		return false
	}
	delete(c.optInFlight, optionID)
	if cur, ok := findAIOptionCurrent(c.transcript.Options, optionID); ok && cur == failedValue {
		if rolled, _, found := setAIOptionCurrent(c.transcript.Options, optionID, prev); found {
			c.transcript.SetOptions(rolled)
		}
	}
	return true
}

// aiChatState holds all AI chat state owned by a Workbench.
type aiChatState struct {
	service              *agents.Service
	serviceRemoteSession *remotessh.Session
	serviceRemoteHandle  string
	serviceRemoteBackend *remotessh.WorkspaceBackend
	// chat is the conversation showing in the panel. background holds those left
	// while running, oldest first, until they are shown again or closed.
	chat            *aiChatSession
	background      []*aiChatSession
	selectedAgentID string
	// closing holds the sessions being taken off their agent, until closed.
	closing map[aiSessionKey]chan struct{}

	// pendingSend queues a preset prompt from a context action while the panel
	// is opening or connecting.
	pendingSend *aiPendingPrompt

	draft          string
	refs           []agents.Ref
	inputHandle    ui.Handle
	inputBoxHandle ui.Handle
	focusInput     bool
	insertNewline  bool
	pickingFiles   bool

	comp    aiCompletionState
	history aiHistoryState
	recent  aiRecentState

	// chatIndex is lazily opened in the background; access guarded by chatIndexMu.
	chatIndexMu    sync.Mutex
	chatIndex      *agents.ChatIndex
	chatIndexTried bool

	// Cached AI markdown themes (normal and muted for thoughts).
	mdThemeDark   bool
	mdThemeFont   string
	mdThemeVer    uint64
	mdThemePal    theme.Palette
	mdThemeNormal *mygomd.Theme
	mdThemeMuted  *mygomd.Theme

	// hostMu guards hostDone and hostClosed for concurrent Host callbacks.
	hostMu     sync.Mutex
	hostDone   chan struct{}
	hostClosed bool

	// opCtx/opCancel bound the history queries made for the showing conversation.
	opCtx    context.Context
	opCancel context.CancelFunc

	// setOptionFn and promptFn override Service calls in unit tests.
	setOptionFn func(ctx context.Context, id agents.ChatID, optionID, value string) ([]acp.ConfigOption, error)
	promptFn    func(ctx context.Context, id agents.ChatID, blocks []acp.ContentBlock) (acp.StopReason, error)
}

func (s *aiChatState) ensureOpContext(parent context.Context) context.Context {
	if s.opCtx == nil {
		if parent == nil {
			parent = context.Background()
		}
		s.opCtx, s.opCancel = context.WithCancel(parent)
	}
	return s.opCtx
}

func (s *aiChatState) resetOpContext(parent context.Context) {
	if s.opCancel != nil {
		s.opCancel()
		s.opCtx, s.opCancel = nil, nil
	}
	if parent != nil && parent.Err() == nil {
		s.opCtx, s.opCancel = context.WithCancel(parent)
	}
}

// applyEventUpdate applies an EventUpdate to the conversation it belongs to, or
// buffers it by ChatID while the showing one is connecting. It returns the
// conversation, nil when none matched yet.
func (s *aiChatState) applyEventUpdate(chatID agents.ChatID, update acp.Update) (chat *aiChatSession, titleChanged bool) {
	if chat = s.find(chatID); chat != nil {
		prevTitle := chat.transcript.Title
		chat.transcript.Apply(update)
		return chat, chat.transcript.Title != prevTitle
	}
	if tr := s.pendingTranscript(chatID); tr != nil {
		tr.Apply(update)
	}
	return nil, false
}

// applyEventPermission attaches a permission request to its conversation or
// buffers it while connecting, as applyEventUpdate does.
func (s *aiChatState) applyEventPermission(ev agents.EventPermission) *aiChatSession {
	if chat := s.find(ev.Chat); chat != nil {
		chat.transcript.SetPermission(ev)
		return chat
	}
	if tr := s.pendingTranscript(ev.Chat); tr != nil {
		tr.SetPermission(ev)
	}
	return nil
}

// pendingTranscript returns the buffer for a chat not known yet, or nil unless
// a conversation is connecting. Only the showing one ever is.
func (s *aiChatState) pendingTranscript(chatID agents.ChatID) *agents.Transcript {
	if s.chat == nil || s.chat.status != aiChatConnecting {
		return nil
	}
	if s.chat.pending == nil {
		s.chat.pending = make(map[agents.ChatID]*agents.Transcript)
	}
	tr := s.chat.pending[chatID]
	if tr == nil {
		tr = &agents.Transcript{}
		s.chat.pending[chatID] = tr
	}
	return tr
}

// clearEventPermission dismisses a resolved permission wherever it is.
func (s *aiChatState) clearEventPermission(id agents.PermissionID) {
	for _, chat := range s.sessions() {
		chat.transcript.ClearPermission(id)
		delete(chat.permResponding, id)
		delete(chat.permFocused, id)
		delete(chat.permHandles, id)
		for _, tr := range chat.pending {
			tr.ClearPermission(id)
		}
	}
}

// adoptPendingTranscript retrieves and adopts any early buffered events for
// info.ID, discards orphaned pending entries, and seeds Options from info when
// no newer config_option_update has already populated them.
func (c *aiChatSession) adoptPendingTranscript(info agents.ChatInfo) *agents.Transcript {
	tr := c.pending[info.ID]
	c.pending = nil
	if tr == nil {
		tr = &agents.Transcript{}
	}
	if len(tr.Options) == 0 && len(info.Options) > 0 {
		tr.SetOptions(info.Options)
	}
	return tr
}

// applyOpenResult reconciles an asynchronous Open/Resume response with chat. It
// returns stale=true if chat closed meanwhile, so the caller must close the
// agent session it opened.
func (s *aiChatState) applyOpenResult(chat *aiChatSession, info agents.ChatInfo, err error) (stale bool) {
	if !s.live(chat) {
		return true
	}
	if err != nil {
		chat.pending = nil
		return false
	}
	chat.info = info
	chat.transcript = chat.adoptPendingTranscript(info)
	chat.status = aiChatReady
	chat.errMsg = ""
	chat.authErr = nil
	chat.authBusy = false
	chat.authErrMsg = ""
	chat.autoScroll = true
	chat.wantScrollBottom = true
	return false
}

// pendingPermissionCount counts the unresolved permission requests of every
// conversation, background ones included.
func (s *aiChatState) pendingPermissionCount() int {
	n := 0
	for _, chat := range s.sessions() {
		n += len(aiPendingPermissions(chat.transcript))
	}
	return n
}

func (w *Workbench) aiPendingPermissionCount() int {
	return w.ai.pendingPermissionCount()
}

// --- Options bar view model ---

// aiOptionsModel partitions ACP ConfigOptions into the three primary selectors
// (model, thought_level, mode) and the overflow "More Options" list.
type aiOptionsModel struct {
	Model        *acp.ConfigOption
	ThoughtLevel *acp.ConfigOption
	Mode         *acp.ConfigOption
	More         []acp.ConfigOption
}

// aiOptionChoice is one flattened selectable value in an option dropdown.
type aiOptionChoice struct {
	Value       string
	Name        string
	Description string
	Selected    bool
}

// aiOptionRow is either a group header or a selectable choice in an option menu.
type aiOptionRow struct {
	IsHeader bool
	Header   string
	Choice   aiOptionChoice
}

// buildAIOptionsModel splits session options by category into the three primary
// selectors and any remaining select options for the More Options menu.
func buildAIOptionsModel(opts []acp.ConfigOption) aiOptionsModel {
	var m aiOptionsModel
	for i := range opts {
		opt := opts[i]
		if opt.Type != "select" {
			continue
		}
		if len(opt.Values()) == 0 {
			continue
		}
		copyOpt := opt
		switch opt.Category {
		case "model":
			if m.Model == nil {
				m.Model = &copyOpt
			} else {
				m.More = append(m.More, copyOpt)
			}
		case "thought_level":
			if m.ThoughtLevel == nil {
				m.ThoughtLevel = &copyOpt
			} else {
				m.More = append(m.More, copyOpt)
			}
		case "mode":
			if m.Mode == nil {
				m.Mode = &copyOpt
			} else {
				m.More = append(m.More, copyOpt)
			}
		default:
			m.More = append(m.More, copyOpt)
		}
	}
	return m
}

// aiOptionCurrentValue returns the string current value of a select ConfigOption.
func aiOptionCurrentValue(opt acp.ConfigOption) string {
	if s, ok := opt.CurrentValue.(string); ok {
		return s
	}
	if opt.CurrentValue == nil {
		return ""
	}
	return fmt.Sprint(opt.CurrentValue)
}

// aiOptionCurrentLabel finds the human-readable display name for opt's current
// value, falling back to the raw value or the option name.
func aiOptionCurrentLabel(opt acp.ConfigOption) string {
	cur := aiOptionCurrentValue(opt)
	if cur != "" {
		for _, v := range opt.Values() {
			if v.Value == cur {
				if v.Name != "" {
					return v.Name
				}
				return v.Value
			}
		}
		return cur
	}
	return opt.Name
}

// flattenAIOptionRows flattens flat options and grouped options into menu rows,
// inserting group headers before each non-empty group.
func flattenAIOptionRows(opt acp.ConfigOption) []aiOptionRow {
	cur := aiOptionCurrentValue(opt)
	rows := make([]aiOptionRow, 0, len(opt.Options)+len(opt.Groups)*2)
	for _, o := range opt.Options {
		name := o.Name
		if name == "" {
			name = o.Value
		}
		rows = append(rows, aiOptionRow{
			Choice: aiOptionChoice{
				Value:       o.Value,
				Name:        name,
				Description: o.Description,
				Selected:    o.Value == cur,
			},
		})
	}
	for _, g := range opt.Groups {
		if len(g.Options) == 0 {
			continue
		}
		if g.Name != "" {
			rows = append(rows, aiOptionRow{IsHeader: true, Header: g.Name})
		}
		for _, o := range g.Options {
			name := o.Name
			if name == "" {
				name = o.Value
			}
			rows = append(rows, aiOptionRow{
				Choice: aiOptionChoice{
					Value:       o.Value,
					Name:        name,
					Description: o.Description,
					Selected:    o.Value == cur,
				},
			})
		}
	}
	return rows
}

// --- Usage formatting ---

// formatAITokenCount formats a token count compactly using k and M suffixes
// (e.g. 512 -> "512", 12340 -> "12.3k", 1000000 -> "1M").
func formatAITokenCount(n int64) string {
	if n < 0 {
		n = 0
	}
	if n < 1000 {
		return strconv.FormatInt(n, 10)
	}
	// Avoid rendering "1000k" when rounding pushes a value >= 999,950 into 1M.
	if n >= 999_950 {
		return formatScaledUnit(float64(n)/1_000_000, "M")
	}
	return formatScaledUnit(float64(n)/1_000, "k")
}

func formatScaledUnit(v float64, suffix string) string {
	rounded := math.Round(v*10) / 10
	if rounded >= 100 {
		return strconv.FormatInt(int64(math.Round(v)), 10) + suffix
	}
	if rounded == math.Trunc(rounded) {
		return strconv.FormatInt(int64(rounded), 10) + suffix
	}
	return strconv.FormatFloat(rounded, 'f', 1, 64) + suffix
}

// formatAIUsageShort returns the compact context bar text (e.g. "12.3k / 1M").
func formatAIUsageShort(u *acp.UpdateUsage) string {
	if u == nil {
		return ""
	}
	used := formatAITokenCount(u.Used)
	if u.Size > 0 {
		return used + " / " + formatAITokenCount(u.Size)
	}
	return used
}

// formatAIUsageTooltip returns the detailed tooltip with exact counts and
// optional cumulative cost.
func formatAIUsageTooltip(u *acp.UpdateUsage) string {
	if u == nil {
		return ""
	}
	used := formatIntWithCommas(u.Used)
	cost := formatAICost(u.Cost)
	if u.Size > 0 {
		size := formatIntWithCommas(u.Size)
		if cost != "" {
			return locales.AiUsageTooltipWithCost(used, size, cost)
		}
		return locales.AiUsageTooltip(used, size)
	}
	if cost != "" {
		return locales.AiUsageTooltipUsedWithCost(used, cost)
	}
	return locales.AiUsageTooltipUsedOnly(used)
}

func formatIntWithCommas(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := strconv.FormatInt(n, 10)
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
	}
	for i := rem; i < len(s); i += 3 {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

func formatAICost(c *acp.UsageCost) string {
	if c == nil {
		return ""
	}
	cur := strings.TrimSpace(c.Currency)
	amount := strconv.FormatFloat(c.Amount, 'f', 4, 64)
	if cur == "" || strings.EqualFold(cur, "USD") {
		return "$" + amount
	}
	return amount + " " + cur
}

// --- Tool call icons, status mapping, and permission defaults ---

// aiToolTone identifies the semantic color role of a tool call status.
type aiToolTone int

const (
	aiToneMuted aiToolTone = iota
	aiToneRunning
	aiToneSuccess
	aiToneWarning
	aiToneDanger
)

// aiToolKindIcon maps an ACP tool call kind to its Lucide SVG icon.
func aiToolKindIcon(kind string) *ui.SVG {
	switch kind {
	case "read":
		return icons.OpenFile
	case "edit":
		return icons.Edit
	case "delete":
		return icons.Delete
	case "move":
		return icons.Move
	case "search":
		return icons.Search
	case "execute":
		return icons.Terminal
	case "think":
		return icons.Brain
	case "fetch":
		return icons.Globe
	default:
		return icons.Wrench
	}
}

// aiToolKindFallbackTitle returns a localized fallback title when a tool call
// has no explicit Title.
func aiToolKindFallbackTitle(kind string) string {
	switch kind {
	case "read":
		return locales.AiToolKindRead()
	case "edit":
		return locales.AiToolKindEdit()
	case "delete":
		return locales.AiToolKindDelete()
	case "move":
		return locales.AiToolKindMove()
	case "search":
		return locales.AiToolKindSearch()
	case "execute":
		return locales.AiToolKindExecute()
	case "think":
		return locales.AiToolKindThink()
	case "fetch":
		return locales.AiToolKindFetch()
	default:
		return locales.AiToolDefaultTitle()
	}
}

// aiToolStatusVisual maps an ACP tool call status to its status icon, semantic
// color tone, and whether it should display a spinner.
func aiToolStatusVisual(status string) (icon *ui.SVG, tone aiToolTone, spinning bool) {
	switch status {
	case "in_progress":
		return nil, aiToneRunning, true
	case "completed":
		return icons.Check, aiToneSuccess, false
	case "failed":
		return icons.Close, aiToneDanger, false
	default:
		return icons.Circle, aiToneMuted, false
	}
}

func aiToolStatusLabel(status string) string {
	switch status {
	case "in_progress":
		return locales.AiToolRunning()
	case "completed":
		return locales.AiToolCompleted()
	case "failed":
		return locales.AiToolFailed()
	default:
		return locales.AiToolPending()
	}
}

// aiPermissionDefaultFocusIndex picks which permission option receives initial
// focus: the first reject_once option, else the first reject* option, else 0.
func aiPermissionDefaultFocusIndex(options []acp.PermissionOption) int {
	if len(options) == 0 {
		return -1
	}
	for i, opt := range options {
		if opt.Kind == "reject_once" {
			return i
		}
	}
	for i, opt := range options {
		if strings.HasPrefix(opt.Kind, "reject") {
			return i
		}
	}
	return 0
}

// aiPermissionOptionIsSecondary reports whether a permission option should use
// secondary styling (reject_once / reject_always) rather than normal styling.
func aiPermissionOptionIsSecondary(kind string) bool {
	return kind == "reject_once" || kind == "reject_always" || strings.HasPrefix(kind, "reject")
}

// --- Reference deduplication ---

// dedupAIRefs appends added refs to existing without duplicates. Matching
// RefSelection or RefDiff updates the stored text in place.
func dedupAIRefs(existing []agents.Ref, added ...agents.Ref) []agents.Ref {
	out := slices.Clone(existing)
	for _, ref := range added {
		if ref.Path == "" && ref.Kind != agents.RefProject && ref.Image == nil {
			continue
		}
		if ref.Path != "" {
			ref.Path = filepath.Clean(ref.Path)
		}
		idx := -1
		for i, cur := range out {
			if sameAIRef(cur, ref) {
				idx = i
				break
			}
		}
		if idx >= 0 {
			if ref.Kind == agents.RefSelection || ref.Kind == agents.RefDiff {
				out[idx].Text = ref.Text
			}
			continue
		}
		out = append(out, ref)
	}
	return out
}

func sameAIRef(a, b agents.Ref) bool {
	if a.Kind != b.Kind {
		return false
	}
	if a.Kind == agents.RefImage && a.Path == "" && b.Path == "" {
		return a.Image == b.Image || a.Image != nil && b.Image != nil && bytes.Equal(a.Image.Data, b.Image.Data)
	}
	samePath := (a.Path == "" && b.Path == "") || (a.Path != "" && b.Path != "" && fsutil.EqualPath(a.Path, b.Path))
	if !samePath {
		return false
	}
	if a.Kind == agents.RefSelection {
		return a.StartLine == b.StartLine && a.EndLine == b.EndLine
	}
	return true
}

// aiAddRefs deduplicates refs into the composer, opens the AI panel, and
// focuses the chat input. Designed for reuse by F30-3 context actions.
func (w *Workbench) aiAddRefs(refs ...agents.Ref) {
	if len(refs) == 0 {
		return
	}
	w.ai.refs = dedupAIRefs(w.ai.refs, refs...)
	w.aiOpen = true
	w.ai.focusInput = true
}

// --- Compact unified diff builder for tool call cards ---

type aiDiffLine struct {
	Kind byte // ' ', '-', '+', '@'
	Text string
}

// buildCompactUnifiedDiff builds a compact unified diff with contextLines of
// surrounding context around each changed hunk using gitx.LineChanges.
func buildCompactUnifiedDiff(oldText, newText string, contextLines int) []aiDiffLine {
	oldLines := splitDiffLines(oldText)
	newLines := splitDiffLines(newText)
	hunks := gitx.LineChanges(oldText, newText)
	if len(hunks) == 0 {
		return nil
	}
	if contextLines < 0 {
		contextLines = 0
	}
	var out []aiDiffLine
	// Group hunks whose context windows overlap.
	for i := 0; i < len(hunks); {
		j := i + 1
		for j < len(hunks) {
			prevEnd := hunks[j-1].BaseStart + hunks[j-1].BaseCount
			if hunks[j].BaseStart-prevEnd > contextLines*2 {
				break
			}
			j++
		}
		first, last := hunks[i], hunks[j-1]
		oldStart := max(0, first.BaseStart-contextLines)
		oldEnd := min(len(oldLines), last.BaseStart+last.BaseCount+contextLines)
		newStart := max(0, first.Start-contextLines)
		newEnd := min(len(newLines), last.Start+last.Count+contextLines)
		out = append(out, aiDiffLine{
			Kind: '@',
			Text: fmt.Sprintf("@@ -%d,%d +%d,%d @@", oldStart+1, oldEnd-oldStart, newStart+1, newEnd-newStart),
		})
		curOld := oldStart
		for k := i; k < j; k++ {
			h := hunks[k]
			for curOld < h.BaseStart && curOld < len(oldLines) {
				out = append(out, aiDiffLine{Kind: ' ', Text: oldLines[curOld]})
				curOld++
			}
			for oi := h.BaseStart; oi < h.BaseStart+h.BaseCount && oi < len(oldLines); oi++ {
				out = append(out, aiDiffLine{Kind: '-', Text: oldLines[oi]})
			}
			for ni := h.Start; ni < h.Start+h.Count && ni < len(newLines); ni++ {
				out = append(out, aiDiffLine{Kind: '+', Text: newLines[ni]})
			}
			curOld = h.BaseStart + h.BaseCount
		}
		for curOld < oldEnd && curOld < len(oldLines) {
			out = append(out, aiDiffLine{Kind: ' ', Text: oldLines[curOld]})
			curOld++
		}
		i = j
	}
	return out
}

func splitDiffLines(text string) []string {
	if text == "" {
		return nil
	}
	text = normalizeBufferText(text)
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// filterAIDiffOnlyChanges omits unchanged context lines (' ') while keeping
// hunk headers and added/removed lines.
func filterAIDiffOnlyChanges(lines []aiDiffLine) []aiDiffLine {
	out := make([]aiDiffLine, 0, len(lines))
	for _, l := range lines {
		if l.Kind == ' ' {
			continue
		}
		out = append(out, l)
	}
	return out
}

// --- Option optimistic updates, defaults, thought levels, and full-access modes ---

func findAIOptionCurrent(opts []acp.ConfigOption, optionID string) (string, bool) {
	for _, opt := range opts {
		if opt.ID == optionID {
			return aiOptionCurrentValue(opt), true
		}
	}
	return "", false
}

// setAIOptionCurrent returns a shallow clone of opts with optionID's CurrentValue
// replaced by value, plus the previous value.
func setAIOptionCurrent(opts []acp.ConfigOption, optionID, value string) (updated []acp.ConfigOption, prev string, found bool) {
	for i, opt := range opts {
		if opt.ID != optionID {
			continue
		}
		prev = aiOptionCurrentValue(opt)
		updated = slices.Clone(opts)
		updated[i].CurrentValue = value
		return updated, prev, true
	}
	return nil, "", false
}

// aiOptionsToApplyOnOpen returns the remembered per-agent defaults that are
// offered by opts and differ from each option's current value, preserving opts order.
func aiOptionsToApplyOnOpen(opts []acp.ConfigOption, defaults map[string]string) []aiOptionUpdate {
	if len(opts) == 0 || len(defaults) == 0 {
		return nil
	}
	var updates []aiOptionUpdate
	for _, opt := range opts {
		if opt.Type != "select" {
			continue
		}
		want, ok := defaults[opt.ID]
		if !ok || want == "" || aiOptionCurrentValue(opt) == want {
			continue
		}
		offered := false
		for _, v := range opt.Values() {
			if v.Value == want {
				offered = true
				break
			}
		}
		if !offered {
			continue
		}
		updates = append(updates, aiOptionUpdate{OptionID: opt.ID, Value: want})
	}
	return updates
}

// aiThoughtLevelBars maps an ACP thought_level value (case-insensitive) to the
// number of lit signal bars (0..4). ok is false for unknown/auto values, which
// fall back to the lightbulb icon.
func aiThoughtLevelBars(value string) (bars int, ok bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "off", "none":
		return 0, true
	case "minimal", "low":
		return 1, true
	case "medium":
		return 2, true
	case "high":
		return 3, true
	case "xhigh", "max":
		return 4, true
	default:
		return 0, false
	}
}

// isFullAccessAIMode reports whether an ACP permission mode value or display
// name represents an unrestricted / bypass mode that runs actions without asking.
func isFullAccessAIMode(value, name string) bool {
	for _, raw := range []string{value, name} {
		s := strings.ToLower(strings.TrimSpace(raw))
		if s == "" {
			continue
		}
		compact := strings.NewReplacer("-", "", "_", "", " ", "").Replace(s)
		if compact == "full" ||
			compact == "bypass" ||
			strings.HasPrefix(compact, "dangerously") ||
			strings.Contains(compact, "bypasspermission") ||
			strings.Contains(compact, "fullaccess") ||
			strings.Contains(compact, "yolo") {
			return true
		}
	}
	return false
}

// aiToolStatusPresentation returns the localized status text and semantic tone
// for a tool call header. Pending permission confirmation takes precedence.
func aiToolStatusPresentation(status string, waitingApproval bool) (label string, tone aiToolTone) {
	if waitingApproval {
		return locales.AiToolWaitingApproval(), aiToneWarning
	}
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "in_progress":
		return locales.AiToolRunning(), aiToneRunning
	case "completed":
		return locales.AiToolCompleted(), aiToneSuccess
	case "failed":
		return locales.AiToolFailed(), aiToneDanger
	case "cancelled", "canceled":
		return locales.AiToolCancelled(), aiToneMuted
	default:
		return locales.AiToolPending(), aiToneMuted
	}
}

// aiPermissionOptionLabel maps ACP permission option kinds to localized labels,
// falling back to the agent's option name or ID for unknown kinds.
func aiPermissionOptionLabel(opt acp.PermissionOption) string {
	switch opt.Kind {
	case "allow_once":
		return locales.AiPermAllowOnce()
	case "allow_always":
		return locales.AiPermAllowAlways()
	case "reject_once":
		return locales.AiPermRejectOnce()
	case "reject_always":
		return locales.AiPermRejectAlways()
	default:
		if opt.Name != "" {
			return opt.Name
		}
		return opt.OptionID
	}
}

// aiPartitionPermissionOptions splits permission options into allow options
// (shown on the left) and reject options (shown on the right), preserving order
// within each group.
func aiPartitionPermissionOptions(options []acp.PermissionOption) (allow, reject []acp.PermissionOption) {
	for _, opt := range options {
		if aiPermissionOptionIsSecondary(opt.Kind) {
			reject = append(reject, opt)
		} else {
			allow = append(allow, opt)
		}
	}
	return allow, reject
}

// aiApprovalDefaultFocusOptionID chooses the option ID that receives default
// keyboard focus on a permission approval card: reject_once first, then any
// reject* option, then the first allow option.
func aiApprovalDefaultFocusOptionID(allow, reject []acp.PermissionOption) string {
	for _, opt := range reject {
		if opt.Kind == "reject_once" {
			return opt.OptionID
		}
	}
	if len(reject) > 0 {
		return reject[0].OptionID
	}
	if len(allow) > 0 {
		return allow[0].OptionID
	}
	return ""
}

// aiPendingPermissions returns all unresolved tool permission requests in
// transcript order.
func aiPendingPermissions(tr *agents.Transcript) []*agents.ToolCall {
	if tr == nil {
		return nil
	}
	var out []*agents.ToolCall
	for i := range tr.Entries {
		if tool := tr.Entries[i].Tool; tool != nil && tool.Permission != nil {
			out = append(out, tool)
		}
	}
	return out
}

// aiApprovalRawInputSummary extracts common command, path, and description/reason
// fields from a tool call's raw JSON input when available.
func aiApprovalRawInputSummary(raw json.RawMessage) (command, path, reason string) {
	if len(raw) == 0 {
		return "", "", ""
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return "", "", ""
	}
	strField := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := obj[k]; ok {
				if s, ok := v.(string); ok {
					if trimmed := strings.TrimSpace(s); trimmed != "" {
						return trimmed
					}
				}
			}
		}
		return ""
	}
	command = strField("command", "cmd", "CommandLine")
	path = strField("path", "file_path", "filePath", "target_file", "TargetFile", "directory", "cwd")
	reason = strField("description", "reason")
	return command, path, reason
}

// aiPartitionWorkspaceRefs converts resolved directory and file paths into
// deduplicated workspace references, counting paths outside root as rejected.
func aiPartitionWorkspaceRefs(dirs, files []string, root string) (refs []agents.Ref, outsideCount int) {
	return aiPartitionWorkspaceRefsWithStyle(fsutil.LocalStyle(), dirs, files, root, false)
}

func aiPartitionWorkspaceRefsWithStyle(style fsutil.PathStyle, dirs, files []string, root string, allowOutside bool) (refs []agents.Ref, outsideCount int) {
	if root == "" {
		return nil, len(dirs) + len(files)
	}
	cleanRoot := style.Clean(root)
	var out []agents.Ref
	for _, d := range dirs {
		if d == "" {
			continue
		}
		clean := style.Clean(d)
		if !allowOutside && !insideWithStyle(style, clean, cleanRoot) {
			outsideCount++
			continue
		}
		if style.Equal(clean, cleanRoot) {
			out = append(out, agents.Ref{Kind: agents.RefProject, Path: cleanRoot})
		} else {
			out = append(out, agents.Ref{Kind: agents.RefDir, Path: clean})
		}
	}
	for _, f := range files {
		if f == "" {
			continue
		}
		clean := style.Clean(f)
		if !allowOutside && !insideWithStyle(style, clean, cleanRoot) {
			outsideCount++
			continue
		}
		out = append(out, agents.Ref{Kind: agents.RefFile, Path: clean})
	}
	return dedupAIRefs(nil, out...), outsideCount
}
