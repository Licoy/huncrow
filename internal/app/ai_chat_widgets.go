package app

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/aibrands"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// aiBrandImage draws an AI agent or model brand bitmap for the current theme
// without tinting.
func aiBrandImage(c *ui.Context, p *theme.Palette, icon *aibrands.Icon, size float32) ui.Element {
	if icon == nil {
		return ui.Element{}
	}
	return ui.Image(c, icon.For(p.Dark)).Label(icon.Name).Size(size, size).Shrink(0)
}

// aiModelBrand resolves a model's brand icon, falling back to its agent's brand
// icon when the model family is unrecognized.
func aiModelBrand(agentID, value, name string) *aibrands.Icon {
	if icon := aibrands.Model(value, name); icon != nil {
		return icon
	}
	return aibrands.Agent(agentID)
}

// aiFit describes how much text the AI composer's option chips display at the
// current panel width, degrading progressively to icon-only chips as space narrows.
type aiFit int

const (
	aiFitFull aiFit = iota
	aiFitCompact
	aiFitShort
	aiFitIcons
)

// aiChipRole identifies which composer selector a chip represents for
// progressive width degradation.
type aiChipRole int

const (
	aiChipMode aiChipRole = iota
	aiChipModel
	aiChipThought
)

// composerFit chooses the composer chip layout tier for a panel width in DIPs.
// A zero width (before layout) defaults to full labels.
func composerFit(width float32) aiFit {
	switch {
	case width <= 0 || width >= theme.AIComposerFullWidth:
		return aiFitFull
	case width >= theme.AIComposerCompactWidth:
		return aiFitCompact
	case width >= theme.AIComposerShortWidth:
		return aiFitShort
	default:
		return aiFitIcons
	}
}

// aiChip is a capsule selector button showing an icon/brand/meter, label, and
// chevron over a translucent wash of its tint.
type aiChip struct {
	Icon     *ui.SVG
	Brand    *aibrands.Icon
	Label    string
	Tip      string
	Tint     ui.Color
	Bare     bool
	LabelMax float32
	Open     bool
	Disabled bool
	Meter    bool
	Level    int
}

// fit adapts ch to the composer fit tier for role. Bare chips include their
// active value in the tooltip so the selection stays readable on hover.
func (ch aiChip) fit(fit aiFit, role aiChipRole) aiChip {
	makeBare := func(c aiChip) aiChip {
		c.Bare = true
		c.LabelMax = 0
		if c.Label != "" && c.Label != c.Tip {
			c.Tip = locales.AiChipValue(c.Tip, c.Label)
		}
		return c
	}
	switch fit {
	case aiFitFull:
		switch role {
		case aiChipMode:
			ch.LabelMax = theme.AIChipModeFullWidth
		case aiChipModel:
			ch.LabelMax = theme.AIChipModelFullWidth
		case aiChipThought:
			ch.LabelMax = theme.AIChipEffortFullWidth
		}
		return ch
	case aiFitCompact:
		switch role {
		case aiChipMode:
			ch.LabelMax = theme.AIChipModeCompactWidth
			return ch
		case aiChipModel:
			ch.LabelMax = theme.AIChipModelCompactWidth
			return ch
		default:
			return makeBare(ch)
		}
	case aiFitShort:
		if role == aiChipModel {
			ch.LabelMax = theme.AIChipModelShortWidth
			return ch
		}
		return makeBare(ch)
	default:
		return makeBare(ch)
	}
}

// build constructs the capsule chip element under key.
func (ch aiChip) build(c *ui.Context, p *theme.Palette, key string) ui.Element {
	tint, wash := ch.Tint, theme.AIChipTintAlpha
	if tint.A == 0 {
		tint, wash = p.Text2, theme.AIChipMutedAlpha
	}
	el := ui.ButtonBase(c.Key(key)).Label(ch.Tip).Tooltip(ch.Tip).
		Padding(theme.Space3, theme.Space6, theme.Space3, theme.Space8).Gap(theme.Space4).
		AlignItems(ui.Center).Radius(theme.RadiusFull).Shrink(0).
		Role(ui.RolePopUpButton).Expanded(ch.Open)
	if ch.Label != "" {
		el.Description(ch.Label)
	}
	if ch.Bare {
		el.Padding(theme.Space3, theme.Space4, theme.Space3, theme.Space6).Gap(theme.Space2)
	}
	setButtonDisabled(el, ch.Disabled)
	switch {
	case ch.Disabled:
		el.Opacity(theme.AIDisabledAlpha)
	case el.Pressed():
		wash *= theme.AIChipPressScale
	case el.Hovered() || ch.Open:
		wash *= theme.AIChipHoverScale
	}
	el.Background(tint.Alpha(wash))
	el.Children(func() {
		switch {
		case ch.Meter:
			ui.Row(c).Size(theme.AIChipIconSize, theme.AIChipIconSize).
				Gap(theme.Space2).AlignItems(ui.End).Padding(theme.Space1, 0).Shrink(0).Children(func() {
				for i := range theme.AIChipMeterBars {
					bar := tint.Alpha(theme.AIChipMeterDimAlpha)
					if i < ch.Level {
						bar = tint
					}
					h := theme.AIChipMeterBarBase + theme.AIChipMeterBarStep*float32(i)
					ui.Box(c).Size(theme.AIChipMeterBarW, h).Radius(theme.Space1).Background(bar)
				}
			})
		case ch.Brand != nil:
			aiBrandImage(c, p, ch.Brand, theme.AIChipIconSize)
		case ch.Icon != nil:
			ui.Icon(c, ch.Icon).FontSize(theme.AIChipIconSize).Shrink(0).TextColor(tint)
		}
		if !ch.Bare && ch.Label != "" {
			w := ch.LabelMax
			if w == 0 {
				w = theme.AIChipLabelMaxWidth
			}
			ui.Text(c, ch.Label).FontSize(theme.FontSmall).FontWeight(theme.WeightMedium).
				TextColor(tint).SingleLine().MaxWidth(w)
		}
		ui.Icon(c, icons.ChevronDown).FontSize(theme.AIChipChevronSize).Shrink(0).TextColor(tint)
	})
	return el
}

// aiBanner renders a rounded semantic notice banner with optional trailing
// action buttons and an optional dismiss button.
func aiBanner(c *ui.Context, p *theme.Palette, col ui.Color, ic *ui.SVG, text string, acts func(), dismiss func()) ui.Element {
	padEnd := theme.Space10
	if acts != nil || dismiss != nil {
		padEnd = theme.Space4
	}
	return ui.Row(c).FillWidth().Padding(theme.Space6, padEnd, theme.Space6, theme.Space10).
		Gap(theme.Space8).AlignItems(ui.Center).Radius(theme.RadiusM).
		Background(col.Alpha(theme.AIBannerBgAlpha)).
		Border(theme.Hairline, col.Alpha(theme.AIBannerBorderAlpha)).
		Role(ui.RoleAlert).Children(func() {
		if ic != nil {
			ui.Icon(c, ic).FontSize(theme.AIChipIconSize).Shrink(0).TextColor(col)
		}
		ui.Text(c, text).FontSize(theme.FontSmall).TextColor(p.Text).Grow(1).Shrink(1).MinWidth(0)
		if acts != nil {
			acts()
		}
		if dismiss != nil {
			IconButton{
				Icon:  icons.Close,
				Label: locales.AiDismissBanner(),
				Size:  Compact,
			}.Build(c.Key("dismiss")).OnClick(dismiss)
		}
	})
}

// aiPillButton builds a capsule text button used for permission approval actions.
func aiPillButton(c *ui.Context, p *theme.Palette, label string, danger, disabled bool) ui.Element {
	b := ui.ButtonBase(c).Label(label).Padding(theme.Space5, theme.Space12).
		Radius(theme.RadiusFull).MinWidth(theme.AIPillMinWidth).
		AlignItems(ui.Center).Justify(ui.Center)
	setButtonDisabled(b, disabled)
	fg := p.Text
	if danger {
		fg = p.Deleted
	}
	switch {
	case disabled:
		b.Background(p.AIFill()).Opacity(theme.AIDisabledAlpha)
	case b.Pressed():
		b.Background(p.Text.Alpha(theme.AIPillPressAlpha))
	case b.Hovered():
		b.Background(p.Text.Alpha(theme.AIPillHoverAlpha))
	default:
		b.Background(p.AIFill())
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(theme.FontUI).FontWeight(theme.WeightMedium).TextColor(fg).SingleLine()
	})
	return b
}

// aiCheckbox renders a compact checkbox with pointer hover cursor.
func aiCheckbox(c *ui.Context, p *theme.Palette, label string, value *bool) ui.Element {
	box := ui.CheckboxBase(c, value).Row().Gap(theme.Space6).AlignItems(ui.Center).
		Label(label).Cursor(ui.CursorPointer)
	box.Children(func() {
		mark := ui.Box(c).Size(theme.CheckSize, theme.CheckSize).Center().Radius(theme.RadiusCheck).
			Background(p.Elev).Border(theme.Hairline, p.Text3).Shrink(0)
		if box.Hovered() {
			mark.Background(p.Hover.Over(p.Elev))
		}
		if *value {
			mark.Background(p.Select).BorderColor(p.Accent)
			mark.Children(func() {
				ui.Icon(c, icons.Check).FontSize(theme.CheckIcon).TextColor(p.AccentText)
			})
		}
		ui.Text(c, label).FontSize(theme.FontCaption).TextColor(p.Text2).SingleLine()
	})
	return box
}

// aiAttachAction defines the trailing IconButton on a composer attachment card.
type aiAttachAction struct {
	Icon    *ui.SVG
	Label   string
	Tooltip string
	Quiet   bool
	OnClick func()
}

// aiAttachItem describes one attachment or reference card displayed in the
// composer strip or above a sent user message.
type aiAttachItem struct {
	Key          string
	Name         string
	Subtitle     string
	Tooltip      string
	FileIconName string
	Icon         *ui.SVG
	URI          string
	Badge        string
	Muted        bool
	OnClick      func()
	Action       *aiAttachAction
}

// aiAttachItemForRef converts a workspace reference into a compact attachment card.
func aiAttachItemForRef(ref agents.Ref, root string) aiAttachItem {
	path := ref.Path
	if ref.Kind == agents.RefProject && path == "" {
		path = root
	}
	base := filepath.Base(path)
	if base == "" || base == "." || base == string(filepath.Separator) {
		base = path
	}
	relDir := aiRelParentDir(path, root)
	tip := ref.Label(root)
	if root != "" && path != "" {
		if rel, err := filepath.Rel(root, path); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
			tip = filepath.ToSlash(rel)
			if ref.Kind == agents.RefSelection {
				tip += ":" + aiLineRangeText(ref.StartLine, ref.EndLine)
			}
		} else {
			tip = path // outside the workspace
		}
	}

	switch ref.Kind {
	case agents.RefImage:
		it := aiImageAttachItem(ref.Image.Name, ref.Image.MimeType)
		if ref.Image.Width > 0 {
			it.Subtitle = fmt.Sprintf("%d×%d · %s", ref.Image.Width, ref.Image.Height, it.Subtitle)
		}
		if tip != "" {
			it.Tooltip = tip
		}
		return it
	case agents.RefFile:
		sub := relDir
		if sub == "" {
			if ext := strings.TrimPrefix(filepath.Ext(base), "."); ext != "" {
				sub = strings.ToUpper(ext)
			}
		}
		return aiAttachItem{
			Name:         base,
			Subtitle:     sub,
			Tooltip:      tip,
			FileIconName: base,
		}
	case agents.RefDir:
		sub := relDir
		if sub == "" {
			sub = locales.AiAttachFolder()
		}
		return aiAttachItem{
			Name:     base,
			Subtitle: sub,
			Tooltip:  tip,
			Icon:     icons.Project,
		}
	case agents.RefProject:
		return aiAttachItem{
			Name:     base,
			Subtitle: locales.AiAttachProject(),
			Tooltip:  tip,
			Icon:     icons.FolderOpen,
		}
	case agents.RefSelection:
		sub := aiLineRangeText(ref.StartLine, ref.EndLine)
		if relDir != "" {
			sub += " · " + relDir
		}
		return aiAttachItem{
			Name:     base,
			Subtitle: sub,
			Tooltip:  tip,
			Icon:     icons.CodeFile,
		}
	case agents.RefDiff:
		sub := locales.AiAttachDiff()
		if relDir != "" {
			sub += " · " + relDir
		}
		return aiAttachItem{
			Name:     base,
			Subtitle: sub,
			Tooltip:  tip,
			Icon:     icons.Diff,
		}
	default:
		return aiAttachItem{
			Name:     base,
			Subtitle: relDir,
			Tooltip:  tip,
			Icon:     icons.OpenFile,
		}
	}
}

// aiImageAttachItem is the card of an image, named by its file if it has one.
func aiImageAttachItem(name, mimeType string) aiAttachItem {
	if name == "" {
		name = locales.AiAttachImage()
	}
	return aiAttachItem{
		Name:     name,
		Subtitle: strings.ToUpper(strings.TrimPrefix(mimeType, "image/")),
		Tooltip:  name,
		Icon:     icons.Image,
	}
}

// aiAttachItemForBlock converts a resource, resource_link or image block in a
// sent user message into a compact attachment card.
func aiAttachItemForBlock(b acp.ContentBlock, root string) (aiAttachItem, bool) {
	switch b.Type {
	case "image":
		name := ""
		if path, _ := parseAIFileURI(b.URI); path != "" {
			name = filepath.Base(path)
		}
		it := aiImageAttachItem(name, b.MimeType)
		if name != "" {
			it.URI = b.URI
		}
		return it, true
	case "resource_link":
		path, line, endLine := parseAIFileURIRange(b.URI)
		name := b.Name
		if name == "" && path != "" {
			name = filepath.Base(path)
		}
		if name == "" {
			name = b.URI
		}
		if name == "" {
			return aiAttachItem{}, false
		}
		isDir := b.MimeType == "" && strings.HasSuffix(name, "/")
		cleanName := strings.TrimSuffix(name, "/")
		sub := aiRelParentDir(path, root)
		if line > 0 {
			lr := aiLineRangeText(line, endLine)
			if sub != "" {
				sub = lr + " · " + sub
			} else {
				sub = lr
			}
		} else if sub == "" && isDir {
			sub = locales.AiAttachFolder()
		} else if sub == "" && !isDir {
			if ext := strings.TrimPrefix(filepath.Ext(cleanName), "."); ext != "" {
				sub = strings.ToUpper(ext)
			}
		}
		it := aiAttachItem{
			Name:     cleanName,
			Subtitle: sub,
			Tooltip:  cleanName,
			URI:      b.URI,
		}
		if path != "" && root != "" {
			if rel, err := filepath.Rel(root, path); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
				it.Tooltip = filepath.ToSlash(rel)
			}
		}
		if isDir {
			it.Icon = icons.Project
		} else {
			it.FileIconName = cleanName
		}
		return it, true

	case "resource":
		if b.Resource == nil || b.Resource.URI == "" {
			return aiAttachItem{}, false
		}
		path, line, endLine := parseAIFileURIRange(b.Resource.URI)
		name := filepath.Base(path)
		if name == "" || name == "." {
			name = b.Resource.URI
		}
		relDir := aiRelParentDir(path, root)
		it := aiAttachItem{
			Name:    name,
			Tooltip: name,
			URI:     b.Resource.URI,
		}
		if path != "" && root != "" {
			if rel, err := filepath.Rel(root, path); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
				it.Tooltip = filepath.ToSlash(rel)
			}
		}
		if line > 0 {
			it.Icon = icons.CodeFile
			it.Subtitle = aiLineRangeText(line, endLine)
			if relDir != "" {
				it.Subtitle += " · " + relDir
			}
		} else {
			it.FileIconName = name
			it.Subtitle = relDir
			if it.Subtitle == "" {
				if ext := strings.TrimPrefix(filepath.Ext(name), "."); ext != "" {
					it.Subtitle = strings.ToUpper(ext)
				}
			}
		}
		return it, true

	default:
		return aiAttachItem{}, false
	}
}

func aiLineRangeText(start, end int) string {
	if start <= 0 {
		return ""
	}
	if end > start {
		return "L" + strconv.Itoa(start) + "-" + strconv.Itoa(end)
	}
	return "L" + strconv.Itoa(start)
}

func aiRelParentDir(path, root string) string {
	if path == "" || root == "" {
		return ""
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "" || rel == "." || strings.HasPrefix(rel, "..") {
		return ""
	}
	dir := filepath.Dir(rel)
	if dir == "." || dir == "" {
		return ""
	}
	return filepath.ToSlash(dir)
}

func parseAIFileURIRange(raw string) (path string, startLine, endLine int) {
	path, startLine = parseAIFileURI(raw)
	if idx := strings.IndexByte(raw, '#'); idx >= 0 {
		frag := strings.TrimPrefix(raw[idx+1:], "L")
		if lo, hi, ok := strings.Cut(frag, ":"); ok {
			if n1, err := strconv.Atoi(lo); err == nil && n1 > 0 {
				startLine = n1
			}
			if n2, err := strconv.Atoi(hi); err == nil && n2 > 0 {
				endLine = n2
			}
		} else if lo, hi, ok := strings.Cut(frag, "-"); ok {
			if n1, err := strconv.Atoi(lo); err == nil && n1 > 0 {
				startLine = n1
			}
			if n2, err := strconv.Atoi(hi); err == nil && n2 > 0 {
				endLine = n2
			}
		}
	}
	return path, startLine, endLine
}

// aiAttachStrip renders compact attachment/reference cards shared between the
// composer (with action buttons) and sent user messages (clickable when openURI != nil).
func (w *Workbench) aiAttachStrip(c *ui.Context, p *theme.Palette, items []aiAttachItem, openURI func(string)) {
	if len(items) == 0 {
		return
	}
	side := theme.AIAttachCardSide
	ui.Row(c.Key("ai-attach-strip")).MinWidth(0).Wrap().Gap(theme.Space6).Children(func() {
		for i, item := range items {
			it := item
			cardKey := "att-" + strconv.Itoa(i)
			if it.Key != "" {
				cardKey = "att-" + it.Key
			}
			hasAction := it.Action != nil
			cardPadEnd := float32(0)
			bodyPadEnd := theme.Space8
			if hasAction {
				cardPadEnd = theme.Space4
				bodyPadEnd = 0
			}
			card := ui.Row(c.Key(cardKey)).MaxWidth(theme.AIAttachCardMaxWidth).
				Shrink(1).MinWidth(0).Height(side).Gap(theme.Space4).Padding(0, cardPadEnd, 0, 0).
				AlignItems(ui.Center).Radius(theme.RadiusM).
				Background(p.Elev).Border(theme.Hairline, p.Line).Clip().Label(it.Name)
			card.Children(func() {
				var body ui.Element
				clickable := it.OnClick != nil || (openURI != nil && it.URI != "")
				if clickable {
					body = ui.ButtonBase(c.Key("body")).Shrink(1).MinWidth(0).Height(side).
						Padding(0, bodyPadEnd, 0, 0).Gap(theme.Space8).AlignItems(ui.Center).Justify(ui.Start).
						Label(it.Name).Tooltip(it.Tooltip).Cursor(ui.CursorPointer)
					if it.Badge != "" {
						body.Description(it.Badge)
					}
					if body.Hovered() || body.Pressed() {
						body.Background(p.Hover.Over(p.Elev))
					}
					if it.OnClick != nil {
						body.OnClick(it.OnClick)
					} else {
						uri := it.URI
						body.OnClick(func() { openURI(uri) })
					}
				} else {
					body = ui.Row(c.Key("body")).Shrink(1).MinWidth(0).Height(side).
						Padding(0, bodyPadEnd, 0, 0).Gap(theme.Space8).AlignItems(ui.Center).Tooltip(it.Tooltip)
				}
				iconColor, nameColor := p.Text2, p.Text
				if it.Muted {
					iconColor, nameColor = p.Text3, p.Text3
				}
				body.Children(func() {
					ui.Box(c).Size(side, side).Shrink(0).Center().Background(p.AIFill()).Children(func() {
						switch {
						case it.FileIconName != "":
							img := fileIconImage(c, w.fileIcons(p).File(it.FileIconName), iconColor)
							if it.Muted {
								img.Opacity(theme.AIDisabledAlpha)
							}
						case it.Icon != nil:
							ui.Icon(c, it.Icon).FontSize(theme.FileIconSize).TextColor(iconColor)
						default:
							ui.Icon(c, icons.OpenFile).FontSize(theme.FileIconSize).TextColor(iconColor)
						}
					})
					ui.Column(c).Shrink(1).MinWidth(0).MaxWidth(theme.AIAttachTextMaxWidth).Children(func() {
						ui.Text(c, it.Name).FontSize(theme.FontSmall).FontWeight(theme.WeightMedium).
							TextColor(nameColor).SingleLine().Shrink(1)
						if it.Subtitle != "" {
							ui.Text(c, it.Subtitle).FontSize(theme.FontCaption).
								TextColor(p.Text3).SingleLine().Shrink(1)
						}
					})
					if it.Badge != "" {
						badgeRow := ui.Row(c.Key("badge")).Height(theme.ThemeBadgeHeight).Padding(0, theme.Space5).
							AlignItems(ui.Center).Shrink(0).Radius(theme.RadiusFull)
						badgeFG := p.AccentText
						if it.Muted {
							badgeRow.Background(p.AIFill()).Border(theme.Hairline, p.Line)
							badgeFG = p.Text3
						} else {
							badgeRow.Background(p.Select)
						}
						badgeRow.Children(func() {
							ui.Text(c, it.Badge).FontSize(theme.FontCount).FontWeight(theme.WeightMedium).
								TextColor(badgeFG).SingleLine()
						})
					}
				})
				if it.Action != nil {
					act := it.Action
					IconButton{
						Icon:    act.Icon,
						Label:   act.Label,
						Tooltip: act.Tooltip,
						Size:    Compact,
						Quiet:   act.Quiet,
					}.Build(c.Key("act")).OnClick(act.OnClick)
				}
			})
		}
	})
}
