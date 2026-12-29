package keymap

import "strings"

// VimControlCommand is a control key reserved by a focused Vim command mode.
type VimControlCommand uint8

const (
	VimRedo VimControlCommand = iota + 1
	VimHalfDown
	VimHalfUp
)

var vimControls = map[Key]VimControlCommand{
	{Mods: Ctrl, Code: "r"}: VimRedo,
	{Mods: Ctrl, Code: "d"}: VimHalfDown,
	{Mods: Ctrl, Code: "u"}: VimHalfUp,
}

// VimControl looks up exact Control bindings independently of app keymaps.
func VimControl(key Key) (VimControlCommand, bool) {
	command, ok := vimControls[key]
	return command, ok
}

// VimEditorAction reports whether the registered editor action can be used
// as a Vim mapping target, independently of the active shortcut preset.
func VimEditorAction(name string) bool {
	known, _ := actionProperties(name)
	return known && strings.HasPrefix(name, "editor.")
}
