package snippets

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Licoy/huncrow/internal/fsutil"
)

// Vars supplies the editor context for Expand. When Rand is shared across
// expansions, the caller is responsible for safe concurrent reads.
type Vars struct {
	FilePath      string
	WorkspaceRoot string
	PathStyle     fsutil.PathStyle // Zero value uses fsutil.LocalStyle().
	CurrentLine   string
	CurrentWord   string
	LineIndex     int
	SelectedText  string
	Clipboard     string
	LineComment   string
	BlockComment  [2]string
	Now           time.Time // zero uses the current time
	Rand          io.Reader // nil uses crypto/rand.Reader
}

var variableValue = map[string]func(Vars) string{
	"TM_SELECTED_TEXT":         func(v Vars) string { return v.SelectedText },
	"SELECTION":                func(v Vars) string { return v.SelectedText },
	"TM_CURRENT_LINE":          func(v Vars) string { return v.CurrentLine },
	"TM_CURRENT_WORD":          func(v Vars) string { return v.CurrentWord },
	"TM_LINE_INDEX":            func(v Vars) string { return strconv.Itoa(v.LineIndex) },
	"TM_LINE_NUMBER":           func(v Vars) string { return strconv.Itoa(v.LineIndex + 1) },
	"TM_FILENAME":              func(v Vars) string { return baseNameWithStyle(v.PathStyle, v.FilePath) },
	"TM_FILENAME_BASE":         fileStem,
	"TM_DIRECTORY":             fileDirectory,
	"TM_FILEPATH":              func(v Vars) string { return v.FilePath },
	"RELATIVE_FILEPATH":        relativeFile,
	"WORKSPACE_NAME":           func(v Vars) string { return baseNameWithStyle(v.PathStyle, v.WorkspaceRoot) },
	"WORKSPACE_FOLDER":         func(v Vars) string { return v.WorkspaceRoot },
	"CLIPBOARD":                func(v Vars) string { return v.Clipboard },
	"CURRENT_YEAR":             timeValue("2006"),
	"CURRENT_YEAR_SHORT":       timeValue("06"),
	"CURRENT_MONTH":            timeValue("01"),
	"CURRENT_MONTH_NAME":       timeValue("January"),
	"CURRENT_MONTH_NAME_SHORT": timeValue("Jan"),
	"CURRENT_DATE":             timeValue("02"),
	"CURRENT_DAY_NAME":         timeValue("Monday"),
	"CURRENT_DAY_NAME_SHORT":   timeValue("Mon"),
	"CURRENT_HOUR":             timeValue("15"),
	"CURRENT_MINUTE":           timeValue("04"),
	"CURRENT_SECOND":           timeValue("05"),
	"CURRENT_SECONDS_UNIX":     func(v Vars) string { return strconv.FormatInt(v.Now.Unix(), 10) },
	"CURRENT_TIMEZONE_OFFSET":  timeValue("-07:00"),
	"RANDOM":                   decimalRandom,
	"RANDOM_HEX":               hexRandom,
	"UUID":                     uuidRandom,
	"LINE_COMMENT":             func(v Vars) string { return v.LineComment },
	"BLOCK_COMMENT_START":      func(v Vars) string { return v.BlockComment[0] },
	"BLOCK_COMMENT_END":        func(v Vars) string { return v.BlockComment[1] },
}

// Variables returns the supported variable names in alphabetical order.
func Variables() []string {
	return slices.Sorted(maps.Keys(variableValue))
}

func baseNameWithStyle(style fsutil.PathStyle, path string) string {
	if path == "" {
		return ""
	}
	return style.Base(path)
}

func fileStem(v Vars) string {
	name := baseNameWithStyle(v.PathStyle, v.FilePath)
	if dot := strings.LastIndexByte(name, '.'); dot > 0 {
		return name[:dot]
	}
	return name
}

func fileDirectory(v Vars) string {
	if v.FilePath == "" {
		return ""
	}
	return v.PathStyle.Dir(v.FilePath)
}

func relativeFile(v Vars) string {
	if v.WorkspaceRoot == "" || v.FilePath == "" {
		return baseNameWithStyle(v.PathStyle, v.FilePath)
	}
	path, err := v.PathStyle.Rel(v.WorkspaceRoot, v.FilePath)
	if err != nil {
		return v.FilePath // Paths on different volumes have no relative spelling.
	}
	return path
}

func timeValue(layout string) func(Vars) string {
	return func(v Vars) string { return v.Now.Format(layout) }
}

// A reader error leaves the variable unset so its default can be used.
func decimalRandom(v Vars) string {
	n, err := rand.Int(v.Rand, big.NewInt(1_000_000))
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%06d", n.Int64())
}

func hexRandom(v Vars) string {
	var b [3]byte
	if _, err := io.ReadFull(v.Rand, b[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(b[:])
}

func uuidRandom(v Vars) string {
	var b [16]byte
	if _, err := io.ReadFull(v.Rand, b[:]); err != nil {
		return ""
	}
	b[6] = b[6]&0x0f | 0x40 // version 4
	b[8] = b[8]&0x3f | 0x80 // RFC variant
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
