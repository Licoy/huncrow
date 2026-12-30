package app

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/format"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type formatFormatterForm struct {
	oldName string
	dialog  *formDialog
	draft   *formatFormDraft
}

func (w *Workbench) openFormatForm(oldName string) {
	var entry settings.Formatter
	if oldName != "" {
		entry = w.set.FormatFormatters[oldName]
	}
	w.openFormatFormWith(oldName, newFormatFormDraft(oldName, entry))
}

func (w *Workbench) openFormatPresetForm(preset format.Preset) {
	w.openFormatFormWith("", newFormatPresetDraft(preset, w.set.FormatFormatters))
}

func (w *Workbench) openFormatFormForKey(key string, isFileType bool) {
	var entry settings.Formatter
	if isFileType {
		entry.FileTypes = []string{key}
	} else if key != "" {
		entry.Languages = []string{key}
	}
	w.openFormatFormWith("", newFormatFormDraft("", entry))
}

func (w *Workbench) openFormatFormWith(oldName string, draft *formatFormDraft) {
	d := &formDialog{
		id:            "format-formatter-form",
		title:         locales.FormatFormAddTitle(),
		primary:       locales.ActionSave(),
		wide:          true,
		noEnterSubmit: true,
	}
	if oldName != "" {
		d.title = locales.FormatFormEditTitle(oldName)
	}
	f := &formatFormatterForm{
		oldName: oldName,
		dialog:  d,
		draft:   draft,
	}
	d.body = func(c *ui.Context, p *theme.Palette, _ *formDialog) { f.body(c, p, w) }
	d.available = func() bool {
		return draft.validate(oldName, w.set.FormatFormatters).valid()
	}
	d.submit = func() {
		v := draft.validate(oldName, w.set.FormatFormatters)
		if !v.valid() {
			return
		}
		w.dismissForm(d)
		w.saveFormatter(oldName, v.name, v.entry)
	}
	w.showForm(d)
}

func (f *formatFormatterForm) body(c *ui.Context, p *theme.Palette, w *Workbench) {
	d, draft := f.dialog, f.draft
	v := draft.validate(f.oldName, w.set.FormatFormatters)

	setupDialogScroll(c.Key("format-form-scroll")).Shrink(1).Gap(theme.Space8).Children(func() {
		nameErrVisible := v.nameErr != "" && (d.attempted || d.edited[&draft.name])
		lspFormField(c.Key("format-name-field"), p, locales.FormatFormName(), locales.FormatFormNameHint(), func() {
			in := d.input(c.Key("format-form-name"), p, locales.FormatFormName(), &draft.name, true).
				Placeholder(locales.FormatFormNamePlaceholder())
			if nameErrVisible {
				in.BorderColor(p.Deleted)
			}
			in.OnChange(func() { d.edit(&draft.name) })
			if nameErrVisible {
				ui.Text(c, v.nameErr).FontSize(theme.FontSmall).TextColor(p.Deleted)
			}
		})

		cmdErrVisible := v.commandErr != "" && (d.attempted || d.edited[&draft.command])
		lspFormField(c.Key("format-command-field"), p, locales.FormatFormCommand(), locales.FormatFormCommandHint(), func() {
			in := d.input(c.Key("format-form-command"), p, locales.FormatFormCommand(), &draft.command, false).
				Font(theme.CodeFont).Placeholder(locales.FormatFormCommandPlaceholder())
			if cmdErrVisible {
				in.BorderColor(p.Deleted)
			}
			in.OnChange(func() { d.edit(&draft.command) })
			if cmdErrVisible {
				ui.Text(c, v.commandErr).FontSize(theme.FontSmall).TextColor(p.Deleted)
			}
		})

		lspFormField(c.Key("format-languages-field"), p, locales.FormatFormLanguages(), locales.FormatFormLanguagesHint(), func() {
			tf := ui.TokenField(c.Key("format-form-languages"), &draft.languages.tokens, nil).
				Placeholder(locales.FormatFormLanguagesPlaceholder()).
				Label(locales.FormatFormLanguages()).
				Query(&draft.languages.query)
			if tf.Changed() {
				d.edit(&draft.languages.query)
			}
			tf.OnChange(func() { d.edit(&draft.languages.query) })
		})

		ftErrVisible := v.fileTypesErr != "" && (d.attempted || d.edited[&draft.fileTypes.query] || strings.TrimSpace(draft.fileTypes.query) != "")
		lspFormField(c.Key("format-file-types-field"), p, locales.FormatFormFileTypes(), locales.FormatFormFileTypesHint(), func() {
			tf := ui.TokenField(c.Key("format-form-file-types"), &draft.fileTypes.tokens, nil).
				Placeholder(locales.FormatFormFileTypesPlaceholder()).
				Label(locales.FormatFormFileTypes()).
				Query(&draft.fileTypes.query)
			if ftErrVisible {
				tf.BorderColor(p.Deleted)
			}
			if tf.Changed() {
				d.edit(&draft.fileTypes.query)
			}
			tf.OnChange(func() { d.edit(&draft.fileTypes.query) })
			if ftErrVisible {
				ui.Text(c, v.fileTypesErr).FontSize(theme.FontSmall).TextColor(p.Deleted)
			}
		})

		if draft.explicitOnly() {
			ui.Row(c.Key("format-form-explicit-only")).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Info).FontSize(theme.IconSmall).TextColor(p.Warning).Shrink(0)
				ui.Text(c, locales.FormatFormExplicitOnlyHint()).FontSize(theme.FontSmall).TextColor(p.Warning)
			})
		}

		lspFormField(c.Key("format-input-field"), p, locales.FormatFormInput(), locales.FormatFormInputHint(), func() {
			prev := draft.inputIndex
			ui.Row(c).Justify(ui.Start).Children(func() {
				Pills(c.Key("format-form-input"), locales.FormatFormInput(), &draft.inputIndex, []Pill{
					{Text: locales.FormatFormInputStdin()},
					{Text: locales.FormatFormInputFile()},
				})
			})
			if draft.inputIndex != prev {
				if draft.inputIndex == formatInputFileIdx {
					draft.hadExplicitStdin = false
				}
			}
			if v.inputErr != "" {
				ui.Text(c, v.inputErr).FontSize(theme.FontSmall).TextColor(p.Deleted)
			}
		})

		envHint := locales.LspServerEnvHint()
		if draft.legacyEnv != nil {
			envHint = locales.LspServerEnvLegacy()
		}
		envErrVisible := v.envErr != "" && (d.attempted || d.edited[&draft.env])
		lspFormField(c.Key("format-env-field"), p, locales.LspServerEnv(), envHint, func() {
			ta := w.textAreaBase(c.Key("format-form-env"), &draft.env).Height(theme.LSPFormAreaHeight).
				Font(theme.CodeFont).FontSize(theme.FontUI).TextColor(p.Text).CaretColor(p.Accent).
				Padding(theme.Space6, theme.Space8).Radius(theme.RadiusM).Background(p.Base).Border(theme.Hairline, p.Line).
				ReadOnly(draft.legacyEnv != nil).Label(locales.LspServerEnv())
			if envErrVisible {
				ta.BorderColor(p.Deleted)
			}
			if ta.Changed() {
				d.edit(&draft.env)
			}
			ta.OnChange(func() { d.edit(&draft.env) })
			if envErrVisible {
				ui.Text(c, v.envErr).FontSize(theme.FontSmall).TextColor(p.Deleted)
			}
		})

		d.check(c.Key("format-form-disabled"), p, locales.FormatFormDisabled(), &draft.disabled, false)
	})
}
