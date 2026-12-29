package app

import (
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/vim"
)

// vimEditor belongs to one document view, even if other views share its buffer.
type vimEditor struct {
	tab    *docTab
	state  *editor.State
	buffer *editor.Buffer
	id     vim.BufferID
}

type vimSelectionStamp struct {
	version   uint64
	selection editor.Selection
	count     int
}

func (v *vimView) selectionStamp() vimSelectionStamp {
	return vimSelectionStamp{
		version: v.buffer.Version(), selection: v.state.Selection(), count: len(v.state.Selections()),
	}
}

func (v *vimView) isVisual() bool {
	mode := v.session.Status().Mode
	return mode == vim.Visual || mode == vim.VisualLine
}

func (v *vimView) rememberVisual() {
	if v.isVisual() && v.current() {
		v.visual = v.selectionStamp()
	}
}

func (v *vimView) visualCurrent() bool {
	return v.isVisual() && v.visual.count == 1 && v.visual == v.selectionStamp()
}

func (v *vimView) syncHostSelection() {
	if v.session.Status().PendingKeys != "" && v.pendingSelection != v.selectionStamp() {
		v.flushVimInsert()
		v.session.CancelPending()
	}
	if v.isVisual() && !v.visualCurrent() {
		v.session.CancelPending()
		v.cancelPrompt()
		mode := vim.Normal
		v.session.Finish(vim.Result{Success: true, Mode: &mode, Cursor: &vim.CursorState{}})
	}
}

func (e vimEditor) current() bool {
	return e.tab.vimState() == e.state && e.state.Buffer == e.buffer
}

func (e vimEditor) Read() vim.Frame {
	if !e.current() {
		return vim.Frame{}
	}
	return vim.Frame{
		BufferID: e.id, Text: e.buffer.Snapshot(),
		Primary: vim.Selection(e.state.Selection()), SelectionCount: len(e.state.Selections()),
		ReadOnly: e.tab.kind == kindRevision || e.state.ReadOnly,
	}
}

func (e vimEditor) Select(selection vim.Selection) error {
	if !e.current() {
		return vimError(vim.StaleSnapshot)
	}
	if !vimSelectionIn(selection, e.buffer.Len()) {
		return vimError(vim.InvalidRange)
	}
	e.state.SetSelections(editor.Selection(selection))
	return nil
}

func vimSelectionIn(s vim.Selection, length int) bool {
	return min(s.Anchor, s.Head) >= 0 && max(s.Anchor, s.Head) <= length
}

func (e vimEditor) writable(id vim.BufferID, version uint64) (vim.Frame, error) {
	frame := e.Read()
	if frame.BufferID == 0 || frame.BufferID != id || frame.Text.Version() != version {
		return vim.Frame{}, vimError(vim.StaleSnapshot)
	}
	if frame.ReadOnly {
		return vim.Frame{}, vimError(vim.ReadOnly)
	}
	return frame, nil
}

func (e vimEditor) Apply(change vim.Change) error {
	frame, err := e.writable(change.BufferID, change.Version)
	if err != nil {
		return err
	}
	if change.Start < 0 || change.End < change.Start || change.End > frame.Text.Len() ||
		!vimByteBoundary(frame.Text, change.Start) || !vimByteBoundary(frame.Text, change.End) ||
		!utf8.ValidString(change.Text) || strings.ContainsRune(change.Text, '\r') ||
		!vimSelectionIn(change.After, frame.Text.Len()-(change.End-change.Start)+len(change.Text)) {
		return vimError(vim.InvalidRange)
	}
	// All document writers publish on the UI thread. Version and Edit are
	// separate MyGo calls. Transact cannot group input across events, so the
	// first version of c needs two undos after typing.
	e.buffer.Edit(editor.Edit{Start: change.Start, End: change.End, Text: change.Text})
	e.state.SetSelections(editor.Selection(change.After))
	return nil
}

func vimByteBoundary(text vim.Text, offset int) bool {
	return offset == text.Len() || utf8.RuneStart(text.Slice(offset, offset+1)[0])
}

func (e vimEditor) OpenLine(above bool, expected vim.Frame) (int, error) {
	if expected.Text == nil {
		return 0, vimError(vim.StaleSnapshot)
	}
	current, err := e.writable(expected.BufferID, expected.Text.Version())
	if err != nil {
		return 0, err
	}
	if current.Primary != expected.Primary || current.SelectionCount != expected.SelectionCount {
		return 0, vimError(vim.StaleSnapshot)
	}
	cmd := editor.NewlineBelow
	if above {
		cmd = editor.NewlineAbove
	}
	original := e.state.Selections()
	e.state.Select(expected.Primary.Head, expected.Primary.Head)
	if !e.state.Run(cmd) {
		e.state.SetSelections(original...)
		return 0, vimError(vim.EditFailed)
	}
	return e.state.Cursor(), nil
}

func (e vimEditor) History(redo bool) (int, bool) {
	frame := e.Read()
	if frame.BufferID == 0 || frame.ReadOnly {
		return 0, false
	}
	cmd := editor.Undo
	if redo {
		if !e.buffer.CanRedo() {
			return 0, false
		}
		cmd = editor.Redo
	} else if !e.buffer.CanUndo() {
		return 0, false
	}
	if !e.state.Run(cmd) {
		return 0, false
	}
	head := vim.NormalCaret(e.buffer.Snapshot(), e.state.Cursor())
	e.state.Select(head, head)
	return head, true
}

// MyGo v0.10.0 exposes no cross-event insert group to end.
func (e vimEditor) EndInsertGroup() {}

func vimError(code vim.MessageCode) error {
	return &vim.CommandError{Message: vim.Message{Code: code, Severity: vim.SeverityError}}
}
