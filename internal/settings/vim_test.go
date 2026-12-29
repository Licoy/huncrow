package settings

import (
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/vim"
)

func TestVimMappingsRoundTrip(t *testing.T) {
	const document = `{
  "editor.vimMode": true,
  "editor.vimMappings": [
    // Same prefix, different commands.
    {"mode":"normal","from":"gd","command":"editor.definition"},
    {"mode":"normal","from":"gi","command":"editor.implementation"},
    {"mode":"visual","from":"gd","command":"editor.peekDefinition"},
    {"mode":"visualLine","from":"gd","command":"editor.peekImplementation"},
    {"mode":"insert","from":"jk","to":"<Esc>"},
    {"mode":"normal","from":"H","to":"gg"},
  ],
}
`
	path := writeSettings(t, document)
	s, warnings, err := Load(path)
	if err != nil || len(warnings) != 0 || len(s.EditorVimMappings) != 6 || !s.EditorVimMode {
		t.Fatalf("loaded %+v, warnings %+v, error %v", s.EditorVimMappings, warnings, err)
	}
	clone := s.Clone()
	clone.EditorVimMappings[0].From = "gr"
	if got := s.EditorVimMappings[0]; got != (vim.Mapping{Mode: "normal", From: "gd", Command: "editor.definition"}) {
		t.Fatalf("mapping was lost or shared: %+v", got)
	}
	saveAndCheck(t, path, s, document)
	if err := Save(path, clone); err != nil {
		t.Fatal(err)
	}
	assertLoadedSettings(t, path, clone, nil)
}

func TestInvalidVimMappings(t *testing.T) {
	const gd = `{"mode":"normal","from":"gd","command":"editor.definition"}`
	const g = `{"mode":"normal","from":"g","command":"editor.definition"}`
	for _, tc := range []struct{ entries, message string }{
		{gd + "," + gd, "duplicate"},
		{gd + "," + g, "ambiguous prefix"},
		{g + "," + gd, "ambiguous prefix"},
		{strings.Replace(gd, "normal", "unknown", 1), "mode"},
		{strings.Replace(gd, "editor.definition", "file.save", 1), "command"},
		{strings.Replace(gd, "editor.definition", "editor.unregistered", 1), "command"},
		{strings.Replace(gd, "gd", "2g", 1), "from"},
		{strings.Replace(gd, "gd", "ix", 1), "prefix"},
		{strings.Replace(gd, "gd", "al", 1), "prefix"},
		{strings.Replace(gd, "gd", ":w", 1), "prefix"},
		{strings.Replace(gd, "gd", "/g", 1), "prefix"},
		{strings.Replace(gd, "gd", "ddx", 1), "prefix"},
		{strings.Replace(gd, "gd", "", 1), "from"},
		{strings.Replace(gd, "gd", `g\n`, 1), "from"},
		{strings.Replace(gd, "{", `{"mode":"visual",`, 1), "duplicate property"},
		{strings.Replace(gd, "{", `{"extra":true,`, 1), "unknown property"},
		{strings.Replace(gd, "{", `{"to":"gg",`, 1), "exactly one"},
		{strings.Replace(gd, "{", `{"to":"",`, 1), "exactly one"},
		{`{"mode":"insert","from":"jk"}`, "exactly one"},
		{`{"mode":"insert","from":"jk","to":"<bogus>"}`, "invalid Vim key"},
		{gd + `,{"mode":"normal","from":"gd","to":"gg"}`, "duplicate"},
		{"null", "null"},
	} {
		path := writeSettings(t, "{\n  \"editor.vimMode\": true,\n  \"editor.vimMappings\": ["+tc.entries+"]\n}")
		got, warnings, err := Load(path)
		if err != nil || !got.EditorVimMode || len(got.EditorVimMappings) != 0 || len(warnings) != 1 ||
			warnings[0].Key != "editor.vimMappings" || warnings[0].Line != 3 || !strings.Contains(warnings[0].Msg, tc.message) {
			t.Errorf("entries %q: mappings %+v, warnings %+v, error %v", tc.entries, got.EditorVimMappings, warnings, err)
		}
	}
}
