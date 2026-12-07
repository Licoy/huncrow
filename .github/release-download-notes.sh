#!/usr/bin/env bash
# Generate the release download table only after all files have been resolved.
set -euo pipefail

if [[ $# -ne 3 ]]; then
  echo "usage: $0 <dist-dir> <tag> <owner/repo>" >&2
  exit 2
fi
dist="$1"
base="https://github.com/$3/releases/download/$2"
shopt -s nullglob

link() {
  local label="$1" pattern="$2" path
  local matches=()
  for path in "$dist"/$pattern; do
    [[ -f "$path" ]] && matches+=("${path##*/}")
  done
  if [[ ${#matches[@]} -ne 1 ]]; then
    echo "expected one asset matching $pattern, found ${#matches[@]}" >&2
    return 1
  fi
  printf '[%s](%s/%s)' "$label" "$base" "${matches[0]}"
}

# Separate assignments preserve each link command's exit status.
mac_arm_dmg="$(link DMG 'huncrow-*-arm64.dmg')"
mac_x64_dmg="$(link DMG 'huncrow-*-amd64.dmg')"
win_x64_setup="$(link Installer 'huncrow-setup-*-amd64.exe')"
win_x64_portable="$(link 'Portable ZIP' 'huncrow-*-windows-amd64-portable.zip')"
win_arm_setup="$(link Installer 'huncrow-setup-*-arm64.exe')"
win_arm_portable="$(link 'Portable ZIP' 'huncrow-*-windows-arm64-portable.zip')"
linux_x64_deb="$(link .deb 'huncrow_*_amd64.deb')"
linux_x64_rpm="$(link .rpm 'huncrow-*.x86_64.rpm')"
linux_x64_tar="$(link .tar.gz 'huncrow-*-linux-amd64.tar.gz')"
linux_arm_deb="$(link .deb 'huncrow_*_arm64.deb')"
linux_arm_rpm="$(link .rpm 'huncrow-*.aarch64.rpm')"
linux_arm_tar="$(link .tar.gz 'huncrow-*-linux-arm64.tar.gz')"
install_sh="$(link install.sh 'install.sh')"
checksums="$(link SHA256SUMS 'SHA256SUMS')"

cat <<EOF

---

## Downloads

### macOS

macOS 13 or later. The disk images are signed and notarized.

| Architecture | Download |
| --- | --- |
| Apple Silicon | $mac_arm_dmg |
| Intel | $mac_x64_dmg |

### Windows

| Architecture | Download |
| --- | --- |
| x64 | $win_x64_setup · $win_x64_portable |
| Arm64 | $win_arm_setup · $win_arm_portable |

The installer puts Huncrow in \`%LOCALAPPDATA%\\Programs\\Huncrow\` for the current user. It requires no administrator rights.

For the portable version, extract the ZIP into a writable folder and run \`Huncrow.exe\`. By default, Huncrow stores its settings in \`%APPDATA%\\Huncrow\`.

Or install and update with [Scoop](https://scoop.sh):

\`\`\`powershell
scoop bucket add licoy https://github.com/Licoy/scoop-bucket
scoop install licoy/huncrow
\`\`\`

### Linux

| Architecture | Download |
| --- | --- |
| x64 (amd64) | $linux_x64_deb · $linux_x64_rpm · $linux_x64_tar |
| Arm64 (aarch64) | $linux_arm_deb · $linux_arm_rpm · $linux_arm_tar |

Install the .deb or .rpm with your package manager. To use the .tar.gz, save $install_sh beside it and run \`sh install.sh\` to install into \`~/.local\`.

Verify downloads with $checksums.
EOF
