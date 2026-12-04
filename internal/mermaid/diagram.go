package mermaid

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strings"

	"github.com/firede/limu"
	"github.com/firede/limu/diagram"
	"github.com/firede/limu/layout"
	"github.com/firede/limu/scene"
	"github.com/firede/limu/text"
)

// LayoutOptions 控制 Mermaid 图的布局参数，不包含颜色等仅影响绘制的视觉样式。
type LayoutOptions struct {
	FontSize      float64
	MaxWidth      float64 // 可用布局宽度，<=0 表示不限制
	KeepDirection bool    // 为 true 时禁止在窄容器下自动切换方向
	Padding       float64 // 仅在 HasPadding 为 true 时覆盖默认留白
	HasPadding    bool
}

// ErrorKind 是渲染失败的类别。
type ErrorKind uint8

const (
	ErrSyntax      ErrorKind = iota + 1 // 语法或语义错误
	ErrUnsupported                      // 不支持的图类型
	ErrTooLarge                         // 超出源码或输出限额
	ErrFailed                           // 布局、渲染失败或超时
)

// Error 描述布局失败，Line 和 Col 从 1 起，0 表示未知。
type Error struct {
	Kind      ErrorKind
	Line, Col int
	Msg       string
}

func (e *Error) Error() string {
	if e.Line > 0 && e.Col > 0 {
		return fmt.Sprintf("line %d col %d: %s", e.Line, e.Col, e.Msg)
	}
	if e.Line > 0 {
		return fmt.Sprintf("line %d: %s", e.Line, e.Msg)
	}
	return e.Msg
}

const (
	defaultFontSize = 14
	maxSourceBytes  = 32 << 10
	maxSourceLines  = 1000
	maxSceneItems   = 20000
	maxSceneBytes   = 4 << 20
)

var allowedLinkSchemes = []string{"http", "https"}

func checkSource(src string) *Error {
	if strings.TrimSpace(src) == "" {
		return &Error{Kind: ErrSyntax, Msg: "empty Mermaid source"}
	}
	if len(src) > maxSourceBytes || strings.Count(strings.TrimSuffix(src, "\n"), "\n") >= maxSourceLines {
		return &Error{Kind: ErrTooLarge, Msg: "Mermaid source exceeds 32 KiB or 1000 lines"}
	}
	return nil
}

func diagramError(err error) *Error {
	var dErr *diagram.Error
	if errors.As(err, &dErr) {
		switch dErr.Code {
		case diagram.UnsupportedDiagram:
			return &Error{Kind: ErrUnsupported, Line: dErr.Line, Col: dErr.Column, Msg: dErr.Message}
		case diagram.Syntax, diagram.Semantic:
			return &Error{Kind: ErrSyntax, Line: dErr.Line, Col: dErr.Column, Msg: dErr.Message}
		case diagram.Limit:
			return &Error{Kind: ErrTooLarge, Line: dErr.Line, Col: dErr.Column, Msg: dErr.Message}
		default:
			return &Error{Kind: ErrFailed, Line: dErr.Line, Col: dErr.Column, Msg: dErr.Message}
		}
	}
	return &Error{Kind: ErrFailed, Msg: err.Error()}
}

func optionsHash(opts LayoutOptions) [sha256.Size]byte {
	fontSize := opts.FontSize
	if !(fontSize > 0) {
		fontSize = defaultFontSize
	}
	maxWidth := opts.MaxWidth
	if !(maxWidth > 0) {
		maxWidth = 0
	}
	padding := 0.0
	if opts.HasPadding {
		padding = opts.Padding
	}
	var flags byte
	if opts.KeepDirection {
		flags |= 1 << 0
	}
	if opts.HasPadding {
		flags |= 1 << 1
	}
	data := make([]byte, 0, 25)
	data = binary.LittleEndian.AppendUint64(data, math.Float64bits(fontSize))
	data = binary.LittleEndian.AppendUint64(data, math.Float64bits(maxWidth))
	data = binary.LittleEndian.AppendUint64(data, math.Float64bits(padding))
	data = append(data, flags)
	return sha256.Sum256(data)
}

func layoutDiagram(src string, opts LayoutOptions, measurer text.Measurer) (*scene.Scene, error) {
	fontSize := opts.FontSize
	if !(fontSize > 0) {
		fontSize = defaultFontSize
	}
	lo := &layout.Options{
		Measurer:      measurer,
		FontSize:      fontSize,
		MaxWidth:      max(opts.MaxWidth, 0),
		KeepDirection: opts.KeepDirection,
		NoImages:      true,
		LinkSchemes:   allowedLinkSchemes,
	}
	if opts.HasPadding {
		pad := opts.Padding
		lo.Padding = &pad
	}
	sc, err := limu.Layout(src, lo)
	if err != nil {
		return nil, err
	}
	sanitizeSceneLinks(sc)
	return sc, nil
}

// sanitizeSceneLinks 仅保留安全的 http/https 外部链接，清空相对路径等不可打开目标，
// 防止绘制层在不可点击的图元上误显示手指光标。
func sanitizeSceneLinks(sc *scene.Scene) {
	if sc == nil {
		return
	}
	for i := range sc.Items {
		if link := sc.Items[i].Link; link != "" && !isSafeExternalLink(link) {
			sc.Items[i].Link = ""
		}
	}
}

func isSafeExternalLink(raw string) bool {
	for i := 0; i < len(raw); i++ {
		if c := raw[i]; c < ' ' || c == 0x7f || c == '\\' {
			return false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return scheme == "http" || scheme == "https"
}

func estimateSceneBytes(sc *scene.Scene) int {
	if sc == nil {
		return 0
	}
	size := 128 + len(sc.Type) + len(sc.Title) + len(sc.Desc)
	for i := range sc.Items {
		it := &sc.Items[i]
		size += 256 + len(it.ID) + len(it.Link) + len(it.Tooltip)
		size += len(it.Parts)*64 + len(it.Route)*16
		for _, part := range it.Parts {
			if part.Path != nil {
				size += len(part.Path.Ops) + len(part.Path.Args)*8
			}
		}
		if it.Label != nil {
			size += 64 + len(it.Label.Widths)*8
			for _, line := range it.Label.Lines {
				size += len(line) * 40
				for _, sp := range line {
					size += len(sp.Text) + len(sp.Icon)
				}
			}
		}
	}
	return size
}
