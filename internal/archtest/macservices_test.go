package archtest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/macservices"
)

// TestMacServicesMenu keeps the Services menu of Info.plist, its
// translations in ServicesMenu.strings and the locale catalogs in step:
// AppKit reads the menu titles from the bundle, not from the catalogs.
func TestMacServicesMenu(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot, "mygo.json"))
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		MacOS struct {
			InfoPlist struct {
				NSServices []struct {
					NSMenuItem      struct{ Default string }
					NSMessage       string
					NSPortName      string
					NSSendFileTypes []string
				}
			}
		}
	}
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	keys := map[string]string{
		macservices.MessageOpen:          "macServiceOpen",
		macservices.MessageOpenNewWindow: "macServiceOpenNewWindow",
	}
	services := config.MacOS.InfoPlist.NSServices
	var messages []string
	en := readLocale(t, "en.json")
	for _, s := range services {
		messages = append(messages, s.NSMessage)
		if s.NSPortName != "Huncrow" || len(s.NSSendFileTypes) == 0 {
			t.Errorf("service %s: port %q, file types %q", s.NSMessage, s.NSPortName, s.NSSendFileTypes)
		}
		if key, ok := keys[s.NSMessage]; ok {
			if want := localeString(t, en, key); s.NSMenuItem.Default != want {
				t.Errorf("service %s: menu item %q, want en.json %s %q", s.NSMessage, s.NSMenuItem.Default, key, want)
			}
		}
	}
	if !slices.Equal(messages, macservices.Messages) {
		t.Fatalf("NSServices messages %q, want %q", messages, macservices.Messages)
	}

	line := regexp.MustCompile(`^"((?:[^"\\]|\\.)*)" = "((?:[^"\\]|\\.)*)";$`)
	for _, lang := range []string{"zh-Hans", "zh-Hant"} {
		t.Run(lang, func(t *testing.T) {
			locale := readLocale(t, lang+".json")
			data, err := os.ReadFile(filepath.Join(repoRoot, "resources", "darwin", lang+".lproj", "ServicesMenu.strings"))
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
				m := line.FindStringSubmatch(l)
				if m == nil {
					t.Fatalf("ServicesMenu.strings: unexpected line %q", l)
				}
				got[m[1]] = m[2]
			}
			want := map[string]string{}
			for _, key := range keys {
				want[localeString(t, en, key)] = localeString(t, locale, key)
			}
			if len(got) != len(want) {
				t.Errorf("ServicesMenu.strings has %d entries, want %d", len(got), len(want))
			}
			for k, v := range want {
				if got[k] != v {
					t.Errorf("ServicesMenu.strings %q = %q, want %q", k, got[k], v)
				}
			}
		})
	}
}

func localeString(t *testing.T, catalog map[string]json.RawMessage, key string) string {
	t.Helper()
	var s string
	if err := json.Unmarshal(catalog[key], &s); err != nil {
		t.Fatalf("locale key %s: %v", key, err)
	}
	return s
}
