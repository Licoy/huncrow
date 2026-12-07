package app

import (
	"fmt"
	"path"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	mdpkg "github.com/Licoy/huncrow/internal/markdown"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type markdownLightboxState struct {
	open    bool
	source  string
	alt     string
	title   string
	img     ui.ImageSource
	w, h    int
	remote  bool
	openURL string
}

func (w *Workbench) openMarkdownImageLightbox(source, alt, title string, img ui.ImageSource, natW, natH int) {
	if img == nil {
		return
	}
	kind, resolved := mdpkg.ResolveAsset("", source)
	remote := kind == mdpkg.AssetRemote && ui.SafeToOpen(resolved)
	openURL := ""
	if remote {
		openURL = resolved
	}
	w.mdLightbox = &markdownLightboxState{
		open:    true,
		source:  source,
		alt:     alt,
		title:   title,
		img:     img,
		w:       natW,
		h:       natH,
		remote:  remote,
		openURL: openURL,
	}
}

func (w *Workbench) markdownLightboxView(c *ui.Context, p *theme.Palette) {
	lb := w.mdLightbox
	if lb == nil {
		return
	}
	winW, winH := c.Size()
	panelW := min(theme.MarkdownLightboxMaxW, max(theme.MarkdownLightboxMinW, winW-2*theme.MarkdownLightboxMargin))
	panelH := min(theme.MarkdownLightboxMaxH, max(theme.MarkdownLightboxMinH, winH-2*theme.MarkdownLightboxMargin))

	ui.DialogBase(c.Key("md-image-lightbox"), &lb.open, func(backdrop, panel ui.Element) {
		backdrop.Background(p.Shadow.Alpha(theme.MarkdownLightboxScrimAlpha))
		theme.ShadowDialog.On(panel, p).
			Width(panelW).Height(panelH).
			Radius(theme.RadiusXL).Background(p.Elev).Border(theme.Hairline, p.Line).
			Column().AlignItems(ui.Stretch).Clip().
			Role(ui.RoleDialog).Label(locales.MarkdownImagePreviewLabel())
		panel.Children(func() {
			// Header bar with caption, dimensions, and actions.
			ui.Row(c.Key("lb-head")).
				AlignItems(ui.Center).
				Padding(theme.Space8, theme.Space12).
				Gap(theme.Space8).
				Background(p.Chrome).
				BorderWidth(0, 0, theme.Hairline, 0).
				BorderColor(p.Line).Children(func() {
				caption := strings.TrimSpace(lb.title)
				if caption == "" {
					caption = strings.TrimSpace(lb.alt)
				}
				if caption == "" {
					caption = markdownLightboxFallbackName(lb.source)
				}
				ui.Icon(c, icons.Image).FontSize(theme.IconSmall).TextColor(p.Text2).Shrink(0)
				ui.Text(c, caption).
					FontSize(theme.FontUI).FontWeight(theme.WeightSemibold).
					TextColor(p.Text).SingleLine().Shrink(1).MinWidth(0).Tooltip(lb.source)
				if lb.w > 0 && lb.h > 0 {
					ui.Text(c, fmt.Sprintf("%d × %d", lb.w, lb.h)).
						FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine().Shrink(0)
				}
				ui.Spacer(c)
				services := c.Services()
				if lb.source != "" {
					IconButton{
						Icon:  icons.Copy,
						Label: locales.MarkdownImageCopyURL(),
						Size:  Small,
					}.Build(c.Key("lb-copy")).OnClick(func() {
						if services != (ui.Services{}) {
							services.WriteClipboard(lb.source)
						} else {
							w.services.WriteClipboard(lb.source)
						}
						w.toast(locales.MarkdownImageURLCopied())
					})
				}
				if lb.remote && lb.openURL != "" {
					IconButton{
						Icon:  icons.ExternalLink,
						Label: locales.MarkdownImageOpenExternal(),
						Size:  Small,
					}.Build(c.Key("lb-open")).OnClick(func() {
						if services != (ui.Services{}) {
							services.OpenURL(lb.openURL)
						} else {
							w.services.OpenURL(lb.openURL)
						}
					})
				}
				IconButton{
					Icon:  icons.Close,
					Label: locales.ActionClose(),
					Size:  Small,
				}.Build(c.Key("lb-close")).AutoFocus().OnClick(func() {
					lb.open = false
				})
			})

			// Image viewport.
			ui.Column(c.Key("lb-body")).
				Grow(1).MinHeight(0).MinWidth(0).
				Center().Padding(theme.Space16).Background(p.Base).Children(func() {
				img := ui.Image(c.Key("lb-img"), lb.img).
					Fit(ui.Contain).
					MaxWidthPercent(100).
					MaxHeightPercent(100).
					Radius(theme.MarkdownImageRadius).
					Role(ui.RoleImage).
					Label(lb.alt)
				if lb.w > 0 && lb.h > 0 {
					img.Width(float32(lb.w)).Height(float32(lb.h)).AspectRatio(float32(lb.w) / float32(lb.h))
				}
			})
		})
	})

	if !lb.open && w.mdLightbox == lb {
		w.mdLightbox = nil
	}
}

func markdownLightboxFallbackName(source string) string {
	s := strings.TrimSpace(source)
	if s == "" || strings.HasPrefix(strings.ToLower(s), "data:") {
		return locales.MarkdownImagePreviewLabel()
	}
	if q := strings.IndexAny(s, "?#"); q >= 0 {
		s = s[:q]
	}
	base := path.Base(strings.ReplaceAll(s, `\`, "/"))
	if base == "" || base == "." || base == "/" {
		return locales.MarkdownImagePreviewLabel()
	}
	return base
}
