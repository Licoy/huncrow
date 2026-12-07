package markdown

import (
	"strings"
	"testing"
)

func TestParseHTMLGitHubImages(t *testing.T) {
	raw := `<img width="651" height="324" alt="1" src="https://github.com/user-attachments/assets/8a5df687?a=1&amp;b=2" />
<img width="50%" style="max-width: 800px; height: 240px" alt="styled" src="https://example.com/a.png#gh-dark-mode-only">`

	frag := ParseHTML(raw)
	if !frag.Handled || frag.Empty {
		t.Fatalf("expected handled non-empty fragment, got %+v", frag)
	}
	var imgs []HTMLNode
	for _, n := range frag.Nodes {
		if n.Kind == HTMLImage {
			imgs = append(imgs, n)
		}
	}
	if len(imgs) != 2 {
		t.Fatalf("got %d images, want 2: %+v", len(imgs), frag.Nodes)
	}

	first := imgs[0]
	if first.URL != "https://github.com/user-attachments/assets/8a5df687?a=1&b=2" {
		t.Fatalf("first URL = %q", first.URL)
	}
	if first.Alt != "1" || first.Width != (HTMLLength{Value: 651, Unit: HTMLUnitPx}) || first.Height != (HTMLLength{Value: 324, Unit: HTMLUnitPx}) {
		t.Fatalf("unexpected first image attrs: %+v", first)
	}
	if src, ok := first.ResolveImageForTheme(false); !ok || src != first.URL {
		t.Fatalf("first ResolveImageForTheme(light) = (%q, %v)", src, ok)
	}

	second := imgs[1]
	if second.Width != (HTMLLength{Value: 50, Unit: HTMLUnitPercent}) ||
		second.MaxWidth != (HTMLLength{Value: 800, Unit: HTMLUnitPx}) ||
		second.Height != (HTMLLength{Value: 240, Unit: HTMLUnitPx}) {
		t.Fatalf("unexpected second style dims: %+v", second)
	}
	if _, ok := second.ResolveImageForTheme(false); ok {
		t.Fatal("dark-mode-only image should be hidden in light mode")
	}
	if src, ok := second.ResolveImageForTheme(true); !ok || src != "https://example.com/a.png" {
		t.Fatalf("dark-mode-only ResolveImageForTheme(dark) = (%q, %v)", src, ok)
	}
}

func TestParseHTMLPictureDarkLight(t *testing.T) {
	raw := `<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://cdn.example.com/w_800,c_scale/dark.png 2x, https://cdn.example.com/dark-1x.png 1x">
  <source media="(prefers-color-scheme: light)" srcset="https://cdn.example.com/light.png">
  <img alt="Logo" src="https://cdn.example.com/fallback.png" width="320">
</picture>`

	frag := ParseHTML(raw)
	if !frag.Handled || len(frag.Nodes) != 1 || frag.Nodes[0].Kind != HTMLImage {
		t.Fatalf("got %+v", frag)
	}
	pic := frag.Nodes[0]
	if src, ok := pic.ResolveImageForTheme(true); !ok || src != "https://cdn.example.com/w_800,c_scale/dark.png" {
		t.Fatalf("dark picture = (%q, %v)", src, ok)
	}
	if src, ok := pic.ResolveImageForTheme(false); !ok || src != "https://cdn.example.com/light.png" {
		t.Fatalf("light picture = (%q, %v)", src, ok)
	}
	if pic.Width.Value != 320 || pic.Alt != "Logo" {
		t.Fatalf("picture inherited attrs = %+v", pic)
	}
}

func TestParseHTMLAlignmentLinksCommentsAndSanitization(t *testing.T) {
	t.Run("aligned linked badges", func(t *testing.T) {
		raw := `<p align="center"><a href="https://github.com/Licoy/huncrow" title="Repo"><img src="badge.svg" alt="CI"></a></p>`
		frag := ParseHTML(raw)
		if !frag.Handled || len(frag.Nodes) != 1 {
			t.Fatalf("got %+v", frag)
		}
		p := frag.Nodes[0]
		if p.Kind != HTMLParagraph || p.Align != HTMLAlignCenter || len(p.Children) != 1 {
			t.Fatalf("unexpected paragraph: %+v", p)
		}
		link := p.Children[0]
		if link.Kind != HTMLLink || link.URL != "https://github.com/Licoy/huncrow" || link.Title != "Repo" {
			t.Fatalf("unexpected link: %+v", link)
		}
		if len(link.Children) != 1 || link.Children[0].Kind != HTMLImage || link.Children[0].URL != "badge.svg" {
			t.Fatalf("unexpected link child: %+v", link.Children)
		}
	})

	t.Run("pure comments hidden", func(t *testing.T) {
		frag := ParseHTML("<!-- markdownlint-disable -->\n<!-- another -->")
		if !frag.Handled || !frag.Empty || len(frag.Nodes) != 0 {
			t.Fatalf("comment fragment = %+v; want Handled && Empty", frag)
		}
	})

	t.Run("dangerous tags stripped", func(t *testing.T) {
		frag := ParseHTML(`<script>alert("xss")</script><style>body{display:none}</style><iframe src="https://evil.test"></iframe>`)
		if !frag.Handled || !frag.Empty || len(frag.Nodes) != 0 {
			t.Fatalf("dangerous fragment = %+v; want Handled && Empty", frag)
		}
	})

	t.Run("unknown custom tag falls back", func(t *testing.T) {
		frag := ParseHTML(`<my-custom-element foo="bar">raw</my-custom-element>`)
		if frag.Handled {
			t.Fatalf("unknown custom tag should not claim Handled: %+v", frag)
		}
	})

	t.Run("details table figure", func(t *testing.T) {
		raw := `<details open><summary>Show <b>more</b></summary><figure><img src="a.png" alt="A"><figcaption>Cap</figcaption></figure></details>
<table><thead><tr><th>Left</th><th align="right">Right</th></tr></thead><tbody><tr><td><img src="b.png"></td><td>Text</td></tr></tbody></table>`
		frag := ParseHTML(raw)
		if !frag.Handled || len(frag.Nodes) != 2 {
			t.Fatalf("got %+v", frag)
		}
		det := frag.Nodes[0]
		if det.Kind != HTMLDetails || !det.Open || len(det.Summary) == 0 || len(det.Children) != 1 || det.Children[0].Kind != HTMLFigure {
			t.Fatalf("details = %+v", det)
		}
		tbl := frag.Nodes[1]
		if tbl.Kind != HTMLTable || len(tbl.Children) != 2 {
			t.Fatalf("table = %+v", tbl)
		}
		if len(tbl.Children[0].Children) != 2 || !tbl.Children[0].Children[0].Header || tbl.Children[0].Children[1].Align != HTMLAlignRight {
			t.Fatalf("table header = %+v", tbl.Children[0])
		}
	})

	t.Run("node cap prevents explosion", func(t *testing.T) {
		raw := "<div>" + strings.Repeat("<span>x</span>", maxHTMLNodes+200) + "</div>"
		frag := ParseHTML(raw)
		if !frag.Handled {
			t.Fatal("expected handled fragment")
		}
	})
}

func TestSplitMarkdownContainers(t *testing.T) {
	t.Run("plain markdown stays unsplit", func(t *testing.T) {
		src := "# Title\n\n<img src=\"a.png\" width=\"200\" />\n\n<p align=\"center\"><img src=\"b.png\" /></p>\n"
		res := SplitMarkdownContainers(src)
		if res.HasContainers {
			t.Fatalf("expected HasContainers=false, got %+v", res)
		}
		if len(res.Segments) != 1 || res.Segments[0].Source != src {
			t.Fatalf("unexpected segments: %+v", res.Segments)
		}
	})

	t.Run("multiline div center and details with blank lines and code fences", func(t *testing.T) {
		src := strings.Join([]string{
			"<div align=\"center\">",
			"",
			"# Huncrow",
			"",
			"Inline `</div>` code must not close div.",
			"",
			"```html",
			"</div>",
			"```",
			"",
			"</div>",
			"",
			"<details open>",
			"<summary>Click to view</summary>",
			"",
			"- [ ] Task item",
			"- **Bold**",
			"",
			"</details>",
			"",
			"[ref]: https://example.com",
		}, "\n")

		res := SplitMarkdownContainers(src)
		if !res.HasContainers {
			t.Fatal("expected HasContainers=true")
		}
		if len(res.Segments) != 3 {
			t.Fatalf("segments = %d, want 3: %+v", len(res.Segments), res.Segments)
		}

		div := res.Segments[0]
		if div.Kind != SegmentHTMLContainer || div.ContainerKind != HTMLContainer || div.Align != HTMLAlignCenter {
			t.Fatalf("seg[0] = %+v", div)
		}
		if div.StartLine != 1 || div.EndLine != 11 {
			t.Fatalf("div lines = %d..%d, want 1..11", div.StartLine, div.EndLine)
		}
		if len(div.Children) != 1 || !strings.Contains(div.Children[0].Source, "```html\n</div>\n```") {
			t.Fatalf("div children = %+v", div.Children)
		}

		det := res.Segments[1]
		if det.Kind != SegmentHTMLContainer || det.ContainerKind != HTMLDetails || !det.Open {
			t.Fatalf("seg[1] = %+v", det)
		}
		if len(det.Summary) != 1 || det.Summary[0].Text != "Click to view" {
			t.Fatalf("details summary = %+v", det.Summary)
		}
		if len(det.Children) != 1 || det.Children[0].StartLine != 16 {
			t.Fatalf("details children = %+v; want StartLine=16 for task line alignment", det.Children)
		}

		if res.LinkDefs != "[ref]: https://example.com" {
			t.Fatalf("LinkDefs = %q", res.LinkDefs)
		}
	})

	t.Run("unclosed container does not swallow document", func(t *testing.T) {
		src := "<div align=\"center\">\n\n# Still rendered\n"
		res := SplitMarkdownContainers(src)
		if res.HasContainers {
			t.Fatalf("unclosed container should not split: %+v", res)
		}
	})

	t.Run("container inside code fence ignored", func(t *testing.T) {
		src := "```html\n<details>\n<summary>Demo</summary>\n\nHello\n</details>\n```\n"
		res := SplitMarkdownContainers(src)
		if res.HasContainers {
			t.Fatalf("code fence container should be ignored: %+v", res)
		}
	})

	t.Run("figure with figcaption", func(t *testing.T) {
		src := "<figure align=\"center\">\n\n![pic](a.png)\n\n<figcaption>Figure 1</figcaption>\n</figure>\n"
		res := SplitMarkdownContainers(src)
		if !res.HasContainers || len(res.Segments) != 1 {
			t.Fatalf("got %+v", res)
		}
		fig := res.Segments[0]
		if fig.ContainerKind != HTMLFigure || fig.Align != HTMLAlignCenter || len(fig.TrailNodes) != 1 || fig.TrailNodes[0].Kind != HTMLFigCaption {
			t.Fatalf("fig = %+v", fig)
		}
	})
}
