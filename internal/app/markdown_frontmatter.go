package app

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	mygomd "github.com/egoist/mygo/ui/markdown"

	mdpkg "github.com/Licoy/huncrow/internal/markdown"
	"github.com/Licoy/huncrow/internal/theme"
)

// markdownFrontMatterView shows fm above the preview body: its fields as a
// key-value table styled like the preview's tables, or its source as a code
// block when it does not split into fields. An empty block shows nothing.
func (w *Workbench) markdownFrontMatterView(c *ui.Context, th *mygomd.Theme, fm mdpkg.FrontMatter) {
	gap := th.FontSize * th.BlockSpacing
	codeText := func(s string) {
		ui.Text(c, s).Font(th.CodeFont).FontSize(th.FontSize * th.CodeSize).
			LineHeight(th.CodeLineHeight).TextColor(th.Text)
	}
	if fm.Fields == nil {
		if strings.TrimSpace(fm.Raw) == "" {
			return
		}
		ui.Box(c).Background(th.CodeBlockBackground).Border(theme.Hairline, th.CodeBlockBorder).
			Radius(th.CodeBlockRadius).Padding(th.FontSize*th.CodeBlockPadding).
			Margin(0, 0, gap, 0).Selectable().Children(func() { codeText(fm.Raw) })
		return
	}
	if len(fm.Fields) == 0 {
		return
	}

	padX, padY := th.FontSize*th.TableCellPadding[0], th.FontSize*th.TableCellPadding[1]
	var keyW float32
	for _, f := range fm.Fields {
		fw, _ := c.MeasureText(0, ui.Span{Text: f.Key, Font: th.Font, Size: th.FontSize, Weight: th.StrongWeight})
		keyW = max(keyW, fw)
	}
	keyW = min(keyW+2*padX, th.FontSize*theme.MarkdownFrontMatterKeyMax)

	ui.Column(c).AlignItems(ui.Stretch).Border(theme.Hairline, th.TableBorder).Radius(theme.RadiusS).Clip().
		Margin(0, 0, gap, 0).Role(ui.RoleTable).Selectable().Children(func() {
		for i, f := range fm.Fields {
			row := ui.Row(c.Key("r-" + strconv.Itoa(i))).AlignItems(ui.Stretch).Role(ui.RoleRow)
			if i > 0 {
				row.BorderWidth(theme.Hairline, 0, 0, 0).BorderColor(th.TableBorder)
			}
			row.Children(func() {
				ui.Box(c.Key("k")).Width(keyW).Shrink(0).Padding(padY, padX).
					Background(th.TableHeader).Role(ui.RoleRowHeader).Children(func() {
					ui.Text(c, f.Key).FontSize(th.FontSize).LineHeight(th.LineHeight).
						FontWeight(th.StrongWeight).TextColor(th.Text)
				})
				ui.Box(c.Key("v")).Grow(1).MinWidth(0).Padding(padY, padX).
					BorderWidth(0, 0, 0, theme.Hairline).BorderColor(th.TableBorder).
					Role(ui.RoleCell).Children(func() {
					if f.Multiline {
						codeText(f.Value)
						return
					}
					ui.Text(c, f.Value).Font(th.Font).FontSize(th.FontSize).
						LineHeight(th.LineHeight).TextColor(th.Text)
				})
			})
		}
	})
}
