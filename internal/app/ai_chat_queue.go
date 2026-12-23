package app

import (
	"slices"
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// Messages sent while an agent is replying wait in their conversation's queue.
// Each turn that ends normally sends the next one, wherever the conversation
// is. Any other end pauses the queue, which then keeps its messages until the
// user resumes or clears it.

// enqueue appends p to the queue.
func (c *aiChatSession) enqueue(p aiPendingPrompt) {
	c.lastPromptID++
	p.id = c.lastPromptID
	c.queue = append(c.queue, p)
}

// requeue puts a prompt that was not sent back at the head of the queue.
func (c *aiChatSession) requeue(p aiPendingPrompt) {
	if p.id == 0 {
		c.lastPromptID++
		p.id = c.lastPromptID
	}
	c.queue = slices.Insert(c.queue, 0, p)
}

// takeQueued removes and returns the queued prompt with this ID.
func (c *aiChatSession) takeQueued(id uint64) (aiPendingPrompt, bool) {
	i := slices.IndexFunc(c.queue, func(p aiPendingPrompt) bool { return p.id == id })
	if i < 0 {
		return aiPendingPrompt{}, false
	}
	p := c.queue[i]
	c.queue = slices.Delete(c.queue, i, i+1)
	if len(c.queue) == 0 {
		c.queuePaused = false
	}
	return p, true
}

// pauseQueue stops the queue from sending on its own.
func (c *aiChatSession) pauseQueue() {
	c.sendNext = 0
	c.queuePaused = len(c.queue) > 0
}

// aiAdvanceQueue sends what follows the turn that just ended: the message the
// user asked to send now, or the head of the queue after a normal end. Stop has
// already paused what was queued by then; a message sent since goes on.
func (w *Workbench) aiAdvanceQueue(chat *aiChatSession, completed bool) {
	if chat.status != aiChatReady {
		chat.pauseQueue()
		return
	}
	if p, ok := chat.takeQueued(chat.sendNext); ok {
		w.aiStartPrompt(chat, p)
		return
	}
	if !completed && !chat.stopped {
		chat.pauseQueue()
	}
	if chat.queuePaused || len(chat.queue) == 0 {
		return
	}
	p, _ := chat.takeQueued(chat.queue[0].id)
	w.aiStartPrompt(chat, p)
}

// aiReturnUnsent gives back a prompt whose turn ended before it was sent.
func (w *Workbench) aiReturnUnsent(chat *aiChatSession, p aiPendingPrompt) {
	if p.id != 0 {
		chat.requeue(p)
	} else {
		w.aiRestoreToChat(chat, p)
	}
}

// aiSendQueuedNow sends a queued message ahead of the others, stopping the
// running turn first. There is no ACP request to add to a turn in progress.
func (w *Workbench) aiSendQueuedNow(chat *aiChatSession, id uint64) {
	if !w.ai.live(chat) || !slices.ContainsFunc(chat.queue, func(p aiPendingPrompt) bool { return p.id == id }) {
		return
	}
	switch {
	case chat.status == aiChatReady:
		p, _ := chat.takeQueued(id)
		w.aiStartPrompt(chat, p)
	case chat.running():
		chat.sendNext = id
		if unsent, ok := w.aiInterrupt(chat); ok {
			chat.requeue(unsent)
			w.aiAdvanceQueue(chat, false)
		}
	}
}

// aiResumeQueue lets a paused queue go on, now or after the running turn.
func (w *Workbench) aiResumeQueue(chat *aiChatSession) {
	if !w.ai.live(chat) {
		return
	}
	chat.queuePaused = false
	if chat.status == aiChatReady {
		w.aiAdvanceQueue(chat, true)
	}
}

func (w *Workbench) aiClearQueue(chat *aiChatSession) {
	chat.queue = nil
	chat.pauseQueue()
}

// aiEditQueued moves a queued message back to the composer.
func (w *Workbench) aiEditQueued(chat *aiChatSession, id uint64) {
	if p, ok := chat.takeQueued(id); ok {
		w.aiRestoreToChat(chat, p)
	}
}

// aiKeepQueue runs replace, which connects a new conversation in place of the
// showing one, and hands it the queue, paused.
func (w *Workbench) aiKeepQueue(replace func()) {
	old := w.ai.chat
	if old == nil || len(old.queue) == 0 {
		replace()
		return
	}
	queue := old.queue
	old.queue = nil
	replace()
	chat := w.ai.chat
	if chat == nil {
		for _, p := range queue {
			w.aiRestorePromptToDraft(p.text, p.refs)
		}
		return
	}
	chat.queue = queue
	chat.lastPromptID = max(chat.lastPromptID, old.lastPromptID)
	chat.pauseQueue()
}

// aiQueueLabel tells how many messages wait in chat's queue, or returns "".
func aiQueueLabel(chat *aiChatSession) string {
	switch n := len(chat.queue); {
	case n == 0:
		return ""
	case chat.queuePaused:
		return locales.AiQueuePaused(n)
	default:
		return locales.AiQueueWaiting(n)
	}
}

// aiQueueStrip lists the queued messages above the composer box.
func (w *Workbench) aiQueueStrip(c *ui.Context, p *theme.Palette, chat *aiChatSession) {
	if chat == nil || len(chat.queue) == 0 {
		return
	}
	paused := chat.queuePaused
	label := aiQueueLabel(chat)
	ui.Column(c.Key("ai-queue")).FillWidth().MinWidth(0).AlignItems(ui.Stretch).Radius(theme.RadiusXL).
		Background(p.AIFill()).Border(theme.Hairline, p.Line).Clip().
		Role(ui.RoleGroup).Label(label).Children(func() {
		ui.Row(c.Key("head")).Height(theme.AIQueueRowHeight).Padding(0, theme.Space6, 0, theme.Space10).Gap(theme.Space6).
			AlignItems(ui.Center).Shrink(0).Children(func() {
			icon, color := icons.List, p.Text2
			if paused {
				icon, color = icons.Pause, p.Warning
			}
			ui.Icon(c, icon).FontSize(theme.IconSmall).TextColor(color).Shrink(0)
			ui.Text(c, label).FontSize(theme.FontCaption).FontWeight(theme.WeightSemibold).
				TextColor(color).SingleLine().MinWidth(0).Grow(1)
			if paused {
				IconButton{
					Icon:     icons.Play,
					Label:    locales.AiQueueResume(),
					Size:     Compact,
					Disabled: chat.status != aiChatReady && !chat.running(),
				}.Build(c.Key("resume")).OnClick(func() { w.aiResumeQueue(chat) })
			}
			IconButton{
				Icon:  icons.Clear,
				Label: locales.AiQueueClear(),
				Size:  Compact,
			}.Build(c.Key("clear")).OnClick(func() { w.aiClearQueue(chat) })
		})
		ui.Scroll(c.Key("rows")).MaxHeight(theme.AIQueueMaxHeight).
			BorderWidth(theme.Hairline, 0, 0, 0).BorderColor(p.Line).Children(func() {
			ui.Column(c).WidthPercent(100).Shrink(0).AlignItems(ui.Stretch).Children(func() {
				for _, item := range chat.queue {
					w.aiQueueRow(c.Key("queued-"+strconv.FormatUint(item.id, 10)), p, chat, item)
				}
			})
		})
	})
}

func (w *Workbench) aiQueueRow(c *ui.Context, p *theme.Palette, chat *aiChatSession, item aiPendingPrompt) {
	text := aiFirstPromptSummary(item.text, item.refs, w.aiRootPath())
	row := ui.Row(c).FillWidth().Height(theme.AIQueueRowHeight).Padding(0, theme.Space6, 0, theme.Space10).
		Gap(theme.Space2).AlignItems(ui.Center)
	if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		ui.Text(c, text).FontSize(theme.FontSmall).TextColor(p.Text).SingleLine().MinWidth(0).Grow(1).Tooltip(item.text)
		if n := len(item.refs); n > 0 {
			ui.Icon(c, icons.Attach).FontSize(theme.IconSmall).TextColor(p.Text3).Shrink(0)
			ui.Text(c, strconv.Itoa(n)).FontSize(theme.FontCaption).TextColor(p.Text3).SingleLine().Shrink(0).
				Margin(0, theme.Space4, 0, 0)
		}
		if chat.sendNext == item.id {
			// Its turn comes once the agent confirms that it stopped.
			ui.Row(c.Key("sending")).Size(theme.TabCloseSize, theme.TabCloseSize).Center().Shrink(0).Children(func() {
				ui.Spinner(c).Size(theme.AISpinnerSize, theme.AISpinnerSize).TextColor(p.AccentText).
					Label(locales.AiQueueSendNow())
			})
		} else {
			tip := ""
			if chat.running() {
				tip = locales.AiQueueSendNowHint()
			}
			IconButton{
				Icon:     icons.Send,
				Label:    locales.AiQueueSendNow(),
				Tooltip:  tip,
				Size:     Compact,
				Disabled: chat.status != aiChatReady && !chat.running(),
			}.Build(c.Key("now")).OnClick(func() { w.aiSendQueuedNow(chat, item.id) })
		}
		IconButton{
			Icon:  icons.Edit,
			Label: locales.AiQueueEdit(),
			Size:  Compact,
		}.Build(c.Key("edit")).OnClick(func() { w.aiEditQueued(chat, item.id) })
		IconButton{
			Icon:  icons.Close,
			Label: locales.AiQueueRemove(),
			Size:  Compact,
		}.Build(c.Key("remove")).OnClick(func() { chat.takeQueued(item.id) })
	})
}
