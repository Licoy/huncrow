<p align="left"><strong>English</strong> · <a href="README_ZH.md">简体中文</a></p>

<p align="center">
  <img src="resources/icon.png" alt="Huncrow logo" width="128" height="128">
</p>

<h1 align="center">Huncrow</h1>

<p align="center">
  <a href="https://huncrow.com">Huncrow Official Website</a> ·
  <a href="https://huncrow.com/download/">Download</a> ·
  <a href="https://github.com/Licoy/huncrow/releases">Releases</a>
</p>

> Huncrow comes from *hunger crow*: a hungry crow, eager to open your files in a blink.

<p align="center">
  <img src="website/og/en.png" alt="Huncrow — fast as a swoop, light yet full of power. A native code editor for macOS, Windows and Linux." width="100%">
</p>

Huncrow is a fast, lightweight native code editor built in Go with [mygo](https://github.com/egoist/mygo) for macOS, Windows and Linux. Rendered purely in native Go with no WebView, it brings editing, LSP intelligence, Git workflow, Markdown preview and an integrated terminal into one desktop app.

## Screenshots

<table>
  <tr>
    <td width="50%" align="center">
      <img src="docs/editor.webp" alt="Editor and file explorer" width="100%"><br>
      Editor and file explorer
    </td>
    <td width="50%" align="center">
      <img src="docs/source-control.webp" alt="Source control and commit graph" width="100%"><br>
      Source control and commit graph
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src="docs/settings.webp" alt="Appearance settings and color themes" width="100%"><br>
      Appearance settings and color themes
    </td>
    <td width="50%" align="center">
      <img src="docs/diff-viewer.webp" alt="Side-by-side diff viewer" width="100%"><br>
      Side-by-side diff viewer
    </td>
  </tr>
</table>

## Features

- **Editing & files**
  - Side-by-side split editors with drag-resizable panes, capsule tabs with pinning, tab wrapping, overflow search and breadcrumbs
  - Multi-encoding support (`UTF-8`, `UTF-8 BOM`, `UTF-16 LE/BE`, `GBK`, `GB18030`, `Big5`, `Shift-JIS`, `Latin-1`), `LF` / `CRLF` switching, automatic indentation detection and configurable auto-save
  - Built-in safeguards for large files (opens files over 20 MiB read-only; rejects files over 256 MiB), binary detection, disk-conflict diffing and native image preview (`PNG`, `JPEG`, `GIF`, `WebP`, `BMP`, `ICO`, `SVG`)
  - Session restore with unsaved draft persistence for both workspace and standalone files
  - File explorer with live file watching, Material Icon Theme file icons and native trash support

- **LSP & code intelligence**
  - Built-in Language Server Protocol client preconfigured for Go (`gopls`), TypeScript / JavaScript (`typescript-language-server`), Python (`pyright`), Rust (`rust-analyzer`) and C / C++ (`clangd`), plus custom servers in `settings.json`
  - Semantic highlighting, autocomplete, hover documentation, go-to-definition with multi-definition picker, inline diagnostics and a clickable Problems panel
  - Automatic server detection with install hints when a language server is not found

- **Navigation & search**
  - Unified Omnibar (`⌘P` / `Ctrl+P` or Double-Shift) with prefix modes: files, `>` commands, `@` symbols, `:` go to line, `#` workspace search and `?` help
  - Concurrent project-wide search and replace with regex, case sensitivity, glob filters and `.gitignore` awareness

- **Git**
  - Source control panel with status indicators, stage / unstage, commit, branch switching and creation, and remote push / pull / fetch / sync with live progress
  - Multi-lane commit history graph with expandable commit details and per-file commit diffs
  - Diff viewer for working-tree, staged, historical commit and external disk-conflict changes
  - Automatic local backup and recovery before discarding changes, plus Workspace Trust confirmation for untrusted repositories

- **Markdown preview**
  - Pure native side-by-side Markdown preview without a WebView
  - Renders tables, task lists, blockquotes, images and syntax-highlighted code fences, with draggable split ratio and automatic theme adaptation

- **Integrated terminal**
  - Native PTY terminal docked alongside Problems and LSP Output in a resizable, maximizable bottom panel
  - Multiple renamable sessions with a 16-color ANSI palette synced to the active editor theme and configurable shell and font size
  - Smart shortcut handling: terminal focus forwards keys to the shell while whitelisted app shortcuts keep working
  - Windows Subsystem for Linux (`\wsl.localhost`): folders open in place, Git and language servers run inside the distribution, and terminals start in the matching distro automatically

- **Themes & customization**
  - 17 built-in light and dark themes (Huncrow, GitHub, Catppuccin, Tokyo Night, One, Gruvbox, Solarized, Rosé Pine, Ayu, Everforest, Vitesse, Dracula, Nord, Monokai Pro, Kanagawa, Night Owl and Quiet Light) with automatic system appearance following
  - Import VS Code color themes from local `.json` / `.vsix` files, Open VSX, Visual Studio Marketplace or direct URLs, plus per-token color customizations
  - Background image behind the whole window with adjustable fit, blur and opacity, plus a translucent window on macOS
  - Live-reloaded `settings.json` and customizable chorded `keybindings.json`

- **Everyday use**
  - Pure Go native rendering with no WebView or browser runtime
  - Embedded JetBrains Mono font, Lucide UI icons and Material Icon Theme file icons
  - Built-in English, Simplified Chinese and Traditional Chinese, plus drop-in JSON language packs
  - Signed in-app delta updates across macOS, Windows and Linux

### Vim key mappings

Open `settings.json` from Settings and add the following entries. In Normal mode, use `gd` and `gi` to jump, `gr` to find references, or `gD` and `gI` to peek at definitions and implementations.

```json
{
  "editor.vimMode": true,
  "editor.vimMappings": [
    { "mode": "normal", "from": "gd", "command": "editor.definition" },
    { "mode": "normal", "from": "gi", "command": "editor.implementation" },
    { "mode": "normal", "from": "gr", "command": "editor.references" },
    { "mode": "normal", "from": "gD", "command": "editor.peekDefinition" },
    { "mode": "normal", "from": "gI", "command": "editor.peekImplementation" },
    { "mode": "normal", "from": "H", "to": "gg" },
    { "mode": "visual", "from": "H", "to": "0" },
    { "mode": "insert", "from": "jk", "to": "<Esc>" }
  ]
}
```

Choose `normal`, `visual`, `visualLine` or `insert` and set one target per mapping. A registered `editor.*` command takes no count. A `to` sequence runs once with native Vim keys, so `2H` above runs `2gg`. Type `jk` within half a second in Insert mode to return to Normal. Otherwise the editor inserts the pending text.

Keys in `from` are case-sensitive. Within a mode, avoid duplicates and overlapping bindings like `g` and `gd`. Outside Insert, a prefix cannot edit text, switch modes or open a prompt. Esc cancels the pending command.

### Vim search

In Normal mode, run `:set ignorecase smartcase incsearch hlsearch` to enable these options for the current view’s Vim session only. Check an option with `:set smartcase?`. Type `/` or `?` to preview forward or backward matches. `/foo` ignores case and `/Foo` respects it. Press Enter to jump or Esc to return without changing your last search. `:noh` (or `:nohlsearch`) hides highlights until the next search or `n`/`N`. Use `:set nohlsearch` to turn highlighting off.

## Installation

Download the latest release for your platform from the [Huncrow download page](https://huncrow.com/download/) or [GitHub Releases](https://github.com/Licoy/huncrow/releases):

- **macOS (13+):** signed and notarized `.dmg` for Apple Silicon (`arm64`) and Intel (`amd64`)
- **Windows:** user-level installer (`.exe`, no admin rights required), portable `.zip` for `x64` and `Arm64`, or [Scoop](https://scoop.sh):
  ```powershell
  scoop bucket add licoy https://github.com/Licoy/scoop-bucket
  scoop install licoy/huncrow
  # update later
  scoop update huncrow
  ```
- **Linux:** `.deb`, `.rpm` or `.tar.gz` (with `install.sh` for per-user install into `~/.local`) for `amd64` and `arm64`; uses native UI without WebKitGTK

Every release includes `SHA256SUMS` to verify downloaded packages.

### Portable user data on Windows

The ZIP build uses `%APPDATA%\Huncrow` by default. If you set `HUNCROW_USER_DATA` to a non-empty path, Huncrow always uses that path.

- To keep settings and workspace state with the app, quit Huncrow completely, create a writable folder named `HuncrowData` next to `Huncrow.exe`, then relaunch.
- To switch back, quit completely and rename `HuncrowData`. This also restores startup if a file, link or unwritable folder with that name blocks it.

Only the user data directory changes. Huncrow leaves existing data in place. Credentials stored in Windows Credential Manager stay there.

## Development

Built with [mygo](https://github.com/egoist/mygo). Requires Go 1.27.4 (`GOTOOLCHAIN` can download it). No cgo is needed.

```sh
# run in development mode
go tool mygo dev

# run a snapshot development app; on macOS prefer an "Apple Development" identity
# stable signing can reduce keychain prompts; self-signing does not guarantee
# access across rebuilds, and macOS may still request authorization
scripts/run-dev-app.sh

# use a separate data directory and open a folder on launch
HUNCROW_USER_DATA=/tmp/huncrow-demo HUNCROW_OPEN=/path/to/repo go tool mygo dev

# tests and checks
go test -race -count=1 ./...
go vet ./...
gofmt -l .

# regenerate locales/catalog_gen.go after editing locales/*.json
go tool mygo generate

# package Linux and macOS into build/
go tool mygo build -platform linux/amd64,linux/arm64,darwin/arm64,darwin/amd64
```

For Windows, run these commands in a separate checkout with Git Bash. The copy step selects the unpadded taskbar icon for both architectures and replaces the shared icon in that checkout.

```sh
cp internal/icons/logo.png resources/icon.png
go tool mygo build -platform windows/amd64,windows/arm64
```

Contributor rules are in [AGENTS.md](AGENTS.md).

## Community Support

- [LinuxDO](https://linux.do)
- [52PoJie](https://52pojie.cn)

## License

Huncrow is licensed under the [GNU Affero General Public License v3.0](LICENSE).
