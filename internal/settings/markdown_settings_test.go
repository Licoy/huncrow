package settings

import (
	"fmt"
	"reflect"
	"testing"
)

func TestLoadMarkdownSettingsValid(t *testing.T) {
	for _, mode := range []string{MarkdownOpenModeEdit, MarkdownOpenModePreview, MarkdownOpenModeSplit} {
		t.Run("openMode/"+mode, func(t *testing.T) {
			source := fmt.Sprintf(`{"markdown.openMode": %q}`, mode)
			want := Defaults()
			want.MarkdownOpenMode = mode
			assertLoadedSettings(t, writeSettings(t, source), want, nil)
		})
	}
	for _, widthMode := range []string{MarkdownPreviewWidthAuto, MarkdownPreviewWidthFull, MarkdownPreviewWidthCustom} {
		t.Run("previewWidthMode/"+widthMode, func(t *testing.T) {
			source := fmt.Sprintf(`{"markdown.previewWidthMode": %q}`, widthMode)
			want := Defaults()
			want.MarkdownPreviewWidthMode = widthMode
			assertLoadedSettings(t, writeSettings(t, source), want, nil)
		})
	}
	for _, width := range []int{MinMarkdownPreviewWidth, DefaultMarkdownPreviewWidth, 1280, MaxMarkdownPreviewWidth} {
		t.Run(fmt.Sprintf("previewWidth/%d", width), func(t *testing.T) {
			source := fmt.Sprintf(`{"markdown.previewWidth": %d}`, width)
			want := Defaults()
			want.MarkdownPreviewWidth = width
			assertLoadedSettings(t, writeSettings(t, source), want, nil)
		})
	}
	for _, policy := range []string{MarkdownRemoteImagesAll, MarkdownRemoteImagesHTTPS, MarkdownRemoteImagesOff} {
		t.Run("remoteImages/"+policy, func(t *testing.T) {
			source := fmt.Sprintf(`{"markdown.remoteImages": %q}`, policy)
			want := Defaults()
			want.MarkdownRemoteImages = policy
			assertLoadedSettings(t, writeSettings(t, source), want, nil)
		})
	}
}

func TestLoadInvalidMarkdownSettings(t *testing.T) {
	for _, tc := range []struct {
		key, valid string
		invalid    []string
	}{
		{"markdown.openMode", `"preview"`, []string{`"raw"`, `true`, `1`, `null`}},
		{"markdown.openOutlineByDefault", `true`, []string{`"true"`, `1`, `null`}},
		{"markdown.previewWidthMode", `"full"`, []string{`"wide"`, `false`, `820`, `null`}},
		{"markdown.previewWidth", `1000`, []string{`0`, `-100`, `559`, `2401`, `960.5`, `"960"`, `null`}},
		{"markdown.remoteImages", `"https"`, []string{`"http"`, `true`, `1`, `null`}},
	} {
		for _, invalid := range tc.invalid {
			t.Run(tc.key+"/"+invalid, func(t *testing.T) {
				source := fmt.Sprintf("{\n  %q: %s,\n  %q: %s\n}\n", tc.key, tc.valid, tc.key, invalid)
				got, warnings, err := Load(writeSettings(t, source))
				if err != nil || !reflect.DeepEqual(got, Defaults()) {
					t.Fatalf("Load = %+v, error = %v; want defaults", got, err)
				}
				if len(warnings) != 1 || warnings[0].Key != tc.key || warnings[0].Line != 3 || warnings[0].Msg == "" {
					t.Fatalf("Load warnings = %v; want %s on line 3", warnings, tc.key)
				}
			})
		}
	}
}

func TestSaveMarkdownSettingsRoundTrip(t *testing.T) {
	const prefix = "{\n  \"future.option\": 1,\n"
	const source = prefix + "}\n"
	const updated = prefix + `  "markdown.openMode": "preview",
  "markdown.openOutlineByDefault": true,
  "markdown.previewWidthMode": "custom",
  "markdown.previewWidth": 1120,
  "markdown.remoteImages": "https",
}
`
	path := writeSettings(t, source)
	s := Defaults()
	s.MarkdownOpenMode = MarkdownOpenModePreview
	s.MarkdownOpenOutline = true
	s.MarkdownPreviewWidthMode = MarkdownPreviewWidthCustom
	s.MarkdownPreviewWidth = 1120
	s.MarkdownRemoteImages = MarkdownRemoteImagesHTTPS

	saveAndCheck(t, path, s, updated)
	assertLoadedSettings(t, path, s, []string{"future.option"})
	saveAndCheck(t, path, Defaults(), source)
	assertLoadedSettings(t, path, Defaults(), []string{"future.option"})
}
