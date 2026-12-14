package app

import (
	"context"
	"errors"

	"github.com/Licoy/huncrow/locales"
)

func (w *Workbench) openAIAdapterOutput() {
	w.showOutputPanel()
	w.output.channel, w.output.tail = outputApp, true
}

func (w *Workbench) reportAIAdapterInstall(name string, err error) {
	message := locales.AiAdapterInstalled(name)
	var notice string
	failed := err != nil && !errors.Is(err, context.Canceled)
	switch {
	case failed:
		message = locales.OutputLSPInstallFailed(name, err.Error())
		notice = locales.AiAdapterInstallFailed(name, truncateRunes(singleLineText(err.Error()), maxLSPNoticeRunes))
	case err != nil:
		message = locales.AiAdapterInstallCanceled(name)
		notice = message
	}
	w.forLSPInstallWindows(func(wb *Workbench) {
		wb.logf(outputApp, failed, message)
	})
	if notice != "" && !w.shutDown {
		w.toastAction(notice, locales.AiAdapterOutput(), w.openAIAdapterOutput)
	}
}
