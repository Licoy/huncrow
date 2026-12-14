package app

import (
	"path"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/wsl"
	"github.com/Licoy/huncrow/locales"
)

// Kotlin LSP opens an exclusive RocksDB index keyed by the workspace root.
// An empty local root makes ProbeWithOptions use and remove a private folder,
// even if a server starts in another window while the probe is running.
func (w *Workbench) kotlinProbeTarget(name, command, root string) (isolated bool, message string) {
	bin := path.Base(strings.ReplaceAll(command, `\`, "/"))
	switch strings.ToLower(bin) {
	case "kotlin-lsp", "kotlin-lsp.sh", "kotlin-lsp.exe", "kotlin-lsp.bat", "kotlin-lsp.cmd":
	default:
		if !strings.EqualFold(strings.TrimSpace(name), "kotlin-lsp") {
			return false, ""
		}
	}
	// Clearing a WSL or SSH root would change the target runtime or leave
	// it without a valid remote directory. Never test a local binary in its place.
	if _, inWSL := wsl.ParsePath(root); !inWSL && !w.isRemote() {
		return true, ""
	}
	if w.lsp.mgr != nil {
		for _, st := range w.lsp.mgr.Status() {
			if (st.State == lsp.Starting || st.State == lsp.Ready) &&
				(st.Name == name || st.Name == "kotlin-lsp" || slices.Contains(st.Languages, "kotlin")) {
				return false, locales.LspProbeKotlinBusy()
			}
		}
	}
	return false, ""
}
