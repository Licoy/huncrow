package settings

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestLoadEditorWordWrapColumn(t *testing.T) {
	for _, column := range []int{0, 40, 80, 240} {
		t.Run(strconv.Itoa(column), func(t *testing.T) {
			source := fmt.Sprintf(`{"editor.wordWrapColumn": 120, "editor.wordWrapColumn": %d}`, column)
			want := Defaults()
			want.EditorWordWrapColumn = column
			assertLoadedSettings(t, writeSettings(t, source), want, nil)
		})
	}
}

func TestLoadInvalidEditorSettings(t *testing.T) {
	for _, test := range []struct {
		key, valid string
		invalid    []string
	}{
		{"editor.selectionMode", `"column"`, []string{`"block"`, `1`, `null`}},
		{"editor.wordWrapColumn", `80`, []string{`20`, `39`, `241`, `300`, `-1`, `40.5`, `"80"`, `null`}},
		{"editor.renderWhitespace", `"all"`, []string{`"invalid"`, `true`, `null`}},
		{"editor.cursorShape", `"block"`, []string{`"beam"`, `[]`, `null`}},
		{"editor.indentGuides", `false`, []string{`"false"`, `0`, `null`}},
		{"editor.scrollPastEnd", `false`, []string{`"true"`, `1`, `null`}},
		{"editor.semanticHighlighting", `false`, []string{`"configuredByTheme"`, `1`, `null`}},
		{"editor.minimap", `false`, []string{`"yes"`, `1`, `null`}},
		{"editor.diffOverview", `false`, []string{`"no"`, `0`, `null`}},
		{"editor.mouseWheelZoom", `false`, []string{`"off"`, `1`, `null`}},
		{"workbench.background.image", `"/a.png"`, []string{`1`, `null`}},
		{"workbench.background.fit", `"contain"`, []string{`"stretch"`, `1`, `null`}},
		{"workbench.background.blur", `10`, []string{`-1`, `61`, `1.5`, `"10"`, `null`}},
		{"workbench.background.translucent", `true`, []string{`"on"`, `1`, `null`}},
		{"workbench.background.chromeOpacity", `0`, []string{`-1`, `101`, `null`}},
		{"workbench.background.contentOpacity", `100`, []string{`-1`, `101`, `null`}},
		{"editor.builtinSnippets", `false`, []string{`"off"`, `1`, `null`}},
	} {
		for _, invalid := range test.invalid {
			t.Run(test.key+"/"+invalid, func(t *testing.T) {
				source := fmt.Sprintf("{\n  %q: %s,\n  %q: %s\n}\n", test.key, test.valid, test.key, invalid)
				got, warnings, err := Load(writeSettings(t, source))
				if err != nil || !reflect.DeepEqual(got, Defaults()) {
					t.Fatalf("Load = %+v, error = %v, want defaults", got, err)
				}
				if len(warnings) != 1 || warnings[0].Key != test.key || warnings[0].Line != 3 || warnings[0].Msg == "" {
					t.Fatalf("Load warnings = %v, want %s on line 3", warnings, test.key)
				}
			})
		}
	}
}

func TestLoadEditorSettingsExplicitTrue(t *testing.T) {
	path := writeSettings(t, `{
  "editor.indentGuides": false,
  "editor.scrollPastEnd": false,
  "editor.semanticHighlighting": false,
  "editor.minimap": false,
  "editor.diffOverview": false,
  "editor.mouseWheelZoom": false,
  "editor.builtinSnippets": false,
  "editor.indentGuides": true,
  "editor.scrollPastEnd": true,
  "editor.semanticHighlighting": true,
  "editor.minimap": true,
  "editor.diffOverview": true,
  "editor.mouseWheelZoom": true,
  "editor.builtinSnippets": true,
}
`)
	assertLoadedSettings(t, path, Defaults(), nil)
}

func TestSaveEditorSettingsRoundTrip(t *testing.T) {
	const prefix = `// Editor settings
{
  "future.option" : [ 1, 2, ], // keep the comment and formatting
  // New settings go below.
`
	const source = prefix + "}\n"
	const updated = prefix + `  "editor.selectionMode": "column",
  "editor.wordWrapColumn": 80,
  "editor.renderWhitespace": "all",
  "editor.cursorShape": "block",
  "editor.indentGuides": false,
  "editor.scrollPastEnd": false,
  "editor.semanticHighlighting": false,
  "editor.minimap": false,
  "editor.diffOverview": false,
  "editor.mouseWheelZoom": false,
  "editor.builtinSnippets": false,
}
`
	path := writeSettings(t, source)
	settings := Defaults()
	settings.EditorSelectionMode = "column"
	settings.EditorWordWrapColumn = 80
	settings.EditorRenderWhitespace = "all"
	settings.EditorCursorShape = "block"
	settings.EditorIndentGuides = false
	settings.EditorScrollPastEnd = false
	settings.EditorSemanticTokens = false
	settings.EditorMinimap = false
	settings.EditorDiffOverview = false
	settings.EditorMouseWheelZoom = false
	settings.EditorBuiltinSnippets = false

	saveAndCheck(t, path, settings, updated)
	assertLoadedSettings(t, path, settings, []string{"future.option"})
	saveAndCheck(t, path, settings, updated)
	saveAndCheck(t, path, Defaults(), source)
	assertLoadedSettings(t, path, Defaults(), []string{"future.option"})
}

func TestSaveEditorSettingWithMultilinePrefix(t *testing.T) {
	const source = `/* Editor settings */
{
  "editor.wordWrapColumn" /* wrap limit */ : // in columns
    40 /* minimum */,
  "future.option" : {"enabled": true,}, // preserve unrelated settings
}
`
	path := writeSettings(t, source)
	settings := Defaults()
	settings.EditorWordWrapColumn = 40
	assertLoadedSettings(t, path, settings, []string{"future.option"})
	settings.EditorWordWrapColumn = 240
	saveAndCheck(t, path, settings, strings.Replace(source, "40 /* minimum */", "240 /* minimum */", 1))
	assertLoadedSettings(t, path, settings, []string{"future.option"})
}
