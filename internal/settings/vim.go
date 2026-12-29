package settings

import (
	"encoding/json"
	"fmt"

	"github.com/Licoy/huncrow/internal/vim"
)

func validateVimMappings(value []vim.Mapping, raw []byte) error {
	// encoding/json alone accepts misspelled and repeated properties.
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return err
	}
	for i, entry := range entries {
		file, warning := parseDocument(entry)
		if warning != nil {
			return fmt.Errorf("[%d]: %s", i, warning.Msg)
		}
		seen := make(map[string]bool)
		for _, prop := range file.properties {
			switch prop.key {
			case "mode", "from", "command", "to":
			default:
				return fmt.Errorf("[%d]: unknown property %q", i, prop.key)
			}
			if seen[prop.key] {
				return fmt.Errorf("[%d]: duplicate property %q", i, prop.key)
			}
			seen[prop.key] = true
		}
		if seen["command"] == seen["to"] {
			return fmt.Errorf("[%d]: expected exactly one of command or to", i)
		}
	}
	return vim.ValidateMappings(value)
}
