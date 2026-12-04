package mermaid

import (
	"errors"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/firede/limu/scene"
)

const issue45Timeline = `timeline
    title 富文本编辑器进化史
    1990s : 混沌初开
          : contenteditable
          : 浏览器原生接管，跨浏览器行为混乱
    2000s : HTML 封装
          : CKEditor · TinyMCE · UEditor
          : HTML 即状态即输出，WYSIWYG 幻觉
    2010 初 : 逃离 DOM
            : Google Docs Canvas 自绘
            : 文档模型与渲染视图首次彻底解耦
    2010 中 : 极简主义
            : Markdown / CommonMark / GFM
            : 放弃能力换一致性，方言碎片化触及天花板
    2010 末 : 扩展困境
            : Remark / MDX
            : JSX in Markdown，仅限开发者场景
    2015–2022 : 结构化革命
              : ProseMirror · Slate.js · Lexical
              : JSON 为真相来源，HTML 只是渲染输出之一
              : OT → CRDT，实时协作民主化
    2023 至今 : AI 时代回潮
              : Markdown 意外复辟
              : 双层架构：JSON/CRDT 存储 + Markdown 协议层
`

func TestRenderSceneTypes(t *testing.T) {
	r := NewRenderer(t.Context(), nil)
	for name, src := range map[string]string{
		"flowchart":    "flowchart TD\nA --> B",
		"sequence":     "sequenceDiagram\nA->>B: hello",
		"architecture": "architecture-beta\n  service db(database)[DB]\n  service api(server)[API]\n  api:R -- L:db",
	} {
		t.Run(name, func(t *testing.T) {
			sc, err := r.Render(t.Context(), src, LayoutOptions{FontSize: 14})
			if err != nil {
				t.Fatal(err)
			}
			if sc == nil || sc.Width <= 0 || sc.Height <= 0 || len(sc.Items) == 0 {
				t.Fatalf("unexpected scene: %+v", sc)
			}
		})
	}
}

func TestRenderTimelineIssue45(t *testing.T) {
	r := NewRenderer(t.Context(), nil)
	wide, err := r.Render(t.Context(), issue45Timeline, LayoutOptions{FontSize: 14, MaxWidth: 960})
	if err != nil {
		t.Fatal(err)
	}
	var periods, events, wrappedEvents int
	for i := range wide.Items {
		it := &wide.Items[i]
		switch it.Role {
		case "timeline.period":
			periods++
			if it.Label == nil || it.Label.Empty() {
				t.Fatalf("timeline.period item %d has empty label", i)
			}
		case "timeline.event":
			events++
			if it.Label != nil && len(it.Label.Lines) > 1 {
				wrappedEvents++
			}
		}
	}
	if periods != 7 {
		t.Fatalf("periods = %d, want 7", periods)
	}
	if events != 22 {
		t.Fatalf("events = %d, want 22", events)
	}
	if wrappedEvents == 0 {
		t.Fatal("expected long CJK timeline events to wrap onto multiple lines")
	}

	narrow, err := r.Render(t.Context(), issue45Timeline, LayoutOptions{FontSize: 14, MaxWidth: 384})
	if err != nil {
		t.Fatal(err)
	}
	if narrow.Width >= wide.Width || narrow.Height <= wide.Height {
		t.Fatalf("narrow layout (%gx%g) did not turn vertically relative to wide (%gx%g)",
			narrow.Width, narrow.Height, wide.Width, wide.Height)
	}
}

func TestRenderSanitizesLinks(t *testing.T) {
	r := NewRenderer(t.Context(), nil)
	src := `flowchart LR
  A[Safe] --> B[Relative] --> C[Bad]
  click A "https://example.com/docs" "Open docs"
  click B "./local.md"
  click C "javascript:alert(1)"
`
	sc, err := r.Render(t.Context(), src, LayoutOptions{FontSize: 14})
	if err != nil {
		t.Fatal(err)
	}
	var safeSeen bool
	for i := range sc.Items {
		link := sc.Items[i].Link
		if link == "" {
			continue
		}
		if link == "https://example.com/docs" {
			safeSeen = true
			continue
		}
		t.Fatalf("unexpected link preserved in scene: %q", link)
	}
	if !safeSeen {
		t.Fatal("expected safe https link to be preserved")
	}
}

func TestRenderLibraryErrors(t *testing.T) {
	r := NewRenderer(t.Context(), nil)
	_, err := r.Render(t.Context(), "flowchart TD\nA -->\n", LayoutOptions{})
	syntax := assertRenderError(t, err, ErrSyntax)
	if syntax.Line <= 0 || syntax.Msg == "" {
		t.Fatalf("syntax error = %+v, want a source line and message", syntax)
	}
	_, err = r.Render(t.Context(), "notARealDiagramType\n  a -> b", LayoutOptions{})
	assertRenderError(t, err, ErrUnsupported)
}

func TestRenderLimits(t *testing.T) {
	r := NewRenderer(t.Context(), nil)
	atLineLimit := strings.Repeat("a\n", 999) + "a"
	atByteLimit := strings.Repeat("a", 32<<10)
	smallScene := &scene.Scene{Width: 100, Height: 60, Items: make([]scene.Item, 2)}
	oversizedItems := &scene.Scene{Width: 100, Height: 60, Items: make([]scene.Item, maxSceneItems+1)}
	oversizedBytes := &scene.Scene{
		Width: 100, Height: 60,
		Items: []scene.Item{{Tooltip: strings.Repeat("x", maxSceneBytes)}},
	}
	var calls atomic.Int32
	r.layout = func(src string, _ LayoutOptions) (*scene.Scene, error) {
		calls.Add(1)
		switch src {
		case "oversized items":
			return oversizedItems, nil
		case "oversized bytes":
			return oversizedBytes, nil
		default:
			return smallScene, nil
		}
	}
	for _, tc := range []struct {
		name, src string
		want      ErrorKind
	}{
		{"blank", " \n\t ", ErrSyntax},
		{"oversized bytes", atByteLimit + "a", ErrTooLarge},
		{"oversized lines", atLineLimit + "\na", ErrTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := r.Render(t.Context(), tc.src, LayoutOptions{})
			assertRenderError(t, err, tc.want)
		})
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("backend calls after invalid sources = %d, want 0", got)
	}
	for _, src := range []string{atByteLimit, atLineLimit} {
		sc, err := r.Render(t.Context(), src, LayoutOptions{})
		if err != nil || sc != smallScene {
			t.Fatalf("Render at the limit returned %v, error %v", sc, err)
		}
	}
	for _, src := range []string{"oversized items", "oversized bytes"} {
		sc, err := r.Render(t.Context(), src, LayoutOptions{})
		assertRenderError(t, err, ErrTooLarge)
		if sc != nil {
			t.Fatalf("%s returned non-nil scene", src)
		}
	}
	if got := calls.Load(); got != 4 {
		t.Fatalf("total backend calls = %d, want 4", got)
	}
}

func TestRenderCachesBySourceAndOptions(t *testing.T) {
	r := NewRenderer(t.Context(), nil)
	var calls atomic.Int32
	r.layout = func(src string, _ LayoutOptions) (*scene.Scene, error) {
		calls.Add(1)
		if src == "broken" {
			return nil, errors.New("renderer backend failed")
		}
		return &scene.Scene{Type: src, Width: 120, Height: 80}, nil
	}
	for _, opts := range []LayoutOptions{
		{FontSize: 14, MaxWidth: 640},
		{FontSize: 14, MaxWidth: 640},
		{FontSize: 14, MaxWidth: 384},
		{FontSize: 16, MaxWidth: 640},
		{FontSize: 14, MaxWidth: 640, KeepDirection: true},
	} {
		if sc, err := r.Render(t.Context(), "diagram", opts); err != nil || sc.Type != "diagram" {
			t.Fatalf("Render = %v, %v", sc, err)
		}
	}
	if got := calls.Load(); got != 4 {
		t.Fatalf("backend calls after option changes = %d, want 4", got)
	}
	for range 2 {
		_, err := r.Render(t.Context(), "broken", LayoutOptions{FontSize: 14})
		if failure := assertRenderError(t, err, ErrFailed); failure.Msg != "renderer backend failed" {
			t.Fatalf("error message = %q, want original backend message", failure.Msg)
		}
	}
	if got := calls.Load(); got != 5 {
		t.Fatalf("backend calls after repeated failure = %d, want 5", got)
	}
}

func TestRenderEvictsLeastRecentlyUsed(t *testing.T) {
	largeTooltip := strings.Repeat("x", (4<<20)-512)
	for _, tc := range []struct {
		name     string
		capacity int
		makeSC   func() *scene.Scene
	}{
		{
			name:     "item count",
			capacity: 64,
			makeSC:   func() *scene.Scene { return &scene.Scene{Width: 10, Height: 10} },
		},
		{
			name:     "total scene bytes",
			capacity: 4,
			makeSC: func() *scene.Scene {
				return &scene.Scene{Width: 10, Height: 10, Items: []scene.Item{{Tooltip: largeTooltip}}}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := NewRenderer(t.Context(), nil)
			var calls atomic.Int32
			payload := tc.makeSC()
			r.layout = func(string, LayoutOptions) (*scene.Scene, error) {
				calls.Add(1)
				return payload, nil
			}
			render := func(src int) {
				t.Helper()
				if sc, err := r.Render(t.Context(), strconv.Itoa(src), LayoutOptions{}); err != nil || sc != payload {
					t.Fatalf("Render(%d) returned %v, error %v", src, sc, err)
				}
			}
			for i := range tc.capacity {
				render(i)
			}
			if _, err, ready := r.Get("0", LayoutOptions{}, nil); !ready || err != nil {
				t.Fatalf("oldest item at capacity = ready %t, error %v", ready, err)
			}
			render(tc.capacity)
			render(0)
			if got := calls.Load(); got != int32(tc.capacity+1) {
				t.Fatalf("recently accessed item was evicted: backend calls = %d", got)
			}
			render(1)
			if got := calls.Load(); got != int32(tc.capacity+2) {
				t.Fatalf("least recently used item survived: backend calls = %d", got)
			}
		})
	}
}

func assertRenderError(t *testing.T, err error, want ErrorKind) *Error {
	t.Helper()
	got, ok := err.(*Error)
	if !ok || got == nil || got.Kind != want {
		t.Fatalf("Render error = %T %v, want *Error of kind %d", err, err, want)
	}
	return got
}
