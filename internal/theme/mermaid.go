package theme

import (
	"github.com/egoist/mygo/ui"
	"github.com/firede/limu/style"
)

// MermaidLook maps palette p and design tokens to a limu style.Look for native
// Mermaid diagram rendering in both light and dark themes.
func MermaidLook(p *Palette) style.Look {
	if p == nil {
		p = For(false)
	}
	return style.Look{
		Theme: &style.Theme{
			Bg:         mermaidColor(p.Chrome),
			Fg:         mermaidColor(p.Text),
			Muted:      mermaidColor(p.Text2),
			Line:       mermaidColor(p.Text2),
			Surface:    mermaidColor(p.Elev),
			SurfaceAlt: mermaidColor(p.Base),
			Border:     mermaidColor(p.Text3),
			Accent:     mermaidColor(p.Accent),
			Critical:   mermaidColor(p.Deleted),
			Series: [8]style.Color{
				mermaidColor(p.GraphColor(0)),
				mermaidColor(p.GraphColor(1)),
				mermaidColor(p.GraphColor(2)),
				mermaidColor(p.GraphColor(3)),
				mermaidColor(p.GraphColor(4)),
				mermaidColor(p.GraphColor(5)),
				mermaidColor(p.Added),
				mermaidColor(p.Deleted),
			},
			Radius:      float64(RadiusS),
			StrokeWidth: MermaidStrokeWidth,
		},
	}
}

func mermaidColor(c ui.Color) style.Color {
	c = c.SRGB()
	return style.Color{R: c.R, G: c.G, B: c.B, A: c.A}
}
