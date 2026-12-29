package vim

import (
	"slices"
	"testing"
)

func TestVimMappingSequence(t *testing.T) {
	m := Mapping{Mode: "normal", From: "q", To: "i文<space>字<Esc><Right><C-d><c-u><C-r>"}
	if err := ValidateMappings([]Mapping{m}); err != nil {
		t.Fatal(err)
	}
	want := []Key{{Text: "i"}, {Text: "文"}, {Text: " "}, {Text: "字"}, {Kind: KeyEscape}, {Kind: KeyRight}, {Kind: KeyHalfDown}, {Kind: KeyHalfUp}, {Kind: KeyRedo}}
	if got, err := m.Keys(); err != nil || !slices.Equal(got, want) {
		t.Fatalf("keys %+v, %v", got, err)
	}
	for _, text := range []string{"", "<invalid>", "<Esc", "\n", "ddZ", "nll", "%j", "/pattern", ":w", "99999j"} {
		m.To = text
		if err := ValidateMappings([]Mapping{m}); err == nil {
			t.Errorf("invalid target %q accepted", text)
		}
	}
}
