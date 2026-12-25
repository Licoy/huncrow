package app

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func TestPasteIntoAIComposer(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	shot := transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, buf.Bytes())))

	w := newTestWorkbench(t, "")
	root := attachTestWorkspace(t, w, map[string]string{"in.txt": "in"})
	outside := t.TempDir()
	for name, data := range map[string][]byte{"notes.txt": []byte("n"), "photo.png": buf.Bytes()} {
		if err := os.WriteFile(filepath.Join(outside, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	updates := make(chan func(), 64)
	w.updateFn = func(fn func()) { updates <- fn }
	chat := newAIChatSession(agents.Agent{ID: "agy", Name: "Antigravity"})
	chat.status, chat.info.ID = aiChatReady, "chat-1"
	chat.info.Agent.AgentCapabilities.PromptCapabilities = acp.PromptCapabilities{Image: true}
	w.ai.chat = chat
	tt := ui.NewTester(func(c *ui.Context) {
		w.services = c.Services()
		w.aiComposer(c, theme.Apply(c, theme.ModeLight), w.ai.chat, 400)
	}, 400, 480)
	w.ai.focusInput = true
	tt.Frame()
	paste := func(data transfer.Data) {
		t.Helper()
		w.ai.refs, w.ai.draft, w.toasts = nil, "", nil
		tt.Frame()
		tt.SetClipboardData(data)
		tt.Command("paste")
		tt.Frame()
	}

	paste(shot)
	if refs := w.ai.refs; len(refs) != 1 || refs[0].Kind != agents.RefImage || refs[0].Path != "" || !bytes.Equal(refs[0].Image.Data, buf.Bytes()) {
		t.Fatalf("pasted image refs = %+v", refs)
	}
	tt.Command("paste")
	if len(w.ai.refs) != 1 {
		t.Fatalf("the same image was attached %d times", len(w.ai.refs))
	}

	// Text wins over the picture of it that office applications copy along.
	paste(transfer.New(transfer.NewItem(transfer.Bytes(transfer.Text, []byte("cells")), transfer.Bytes(transfer.PNG, buf.Bytes()))))
	if w.ai.draft != "cells" || len(w.ai.refs) != 0 {
		t.Fatalf("pasted text: draft = %q, refs = %+v", w.ai.draft, w.ai.refs)
	}

	// Files attach wherever they are, pictures among them as images.
	data, err := transfer.FileData(filepath.Join(root, "in.txt"), filepath.Join(outside, "notes.txt"), filepath.Join(outside, "photo.png"))
	if err != nil {
		t.Fatal(err)
	}
	paste(data)
	drainFileTreeUpdates(t, updates, tt, func() bool { return len(w.ai.refs) == 3 }, "the files to attach")
	if refs := w.ai.refs; refs[0].Kind != agents.RefImage || refs[0].Path != filepath.Join(outside, "photo.png") ||
		refs[1].Kind != agents.RefFile || refs[2].Path != filepath.Join(outside, "notes.txt") || w.ai.draft != "" {
		t.Fatalf("pasted files: draft = %q, refs = %+v", w.ai.draft, refs)
	}

	// An agent without images says so instead of failing on send.
	chat.info.Agent.AgentCapabilities.PromptCapabilities.Image = false
	paste(shot)
	if len(w.ai.refs) != 0 || len(w.toasts) != 1 || w.toasts[0].Title != locales.AiAttachImageUnsupported() {
		t.Fatalf("unsupported image: refs = %+v, toasts = %+v", w.ai.refs, w.toasts)
	}

	// Custom API conversations stay within the workspace.
	chat.agent.ProviderID = "p"
	paste(data)
	drainFileTreeUpdates(t, updates, tt, func() bool { return len(w.toasts) == 1 }, "the outside files to be refused")
	if refs := w.ai.refs; len(refs) != 1 || refs[0].Kind != agents.RefFile || filepath.Base(refs[0].Path) != "in.txt" {
		t.Fatalf("custom API refs = %+v, want the workspace file alone", refs)
	}
}

func TestImageAttachItems(t *testing.T) {
	img := &agents.Image{MimeType: "image/png", Width: 20, Height: 10}
	if it := aiAttachItemForRef(agents.Ref{Kind: agents.RefImage, Image: img}, "/w"); it.Name != locales.AiAttachImage() || it.Subtitle != "20×10 · PNG" {
		t.Errorf("pasted image card = %+v", it)
	}
	uri := acp.ResourceLinkBlock(filepath.Join(t.TempDir(), "shot.png")).URI
	for _, tt := range []struct{ uri, name string }{{"", locales.AiAttachImage()}, {uri, "shot.png"}} {
		it, ok := aiAttachItemForBlock(acp.ContentBlock{Type: "image", MimeType: "image/png", URI: tt.uri}, "/w")
		if !ok || it.Name != tt.name || it.URI != tt.uri {
			t.Errorf("sent image card = %+v, %v", it, ok)
		}
	}
}

func TestPromptSummaryOfPastedImage(t *testing.T) {
	refs := []agents.Ref{{Kind: agents.RefImage, Image: &agents.Image{MimeType: "image/png"}}}
	if got := aiFirstPromptSummary("", refs, "/w"); got != locales.AiAttachImage() {
		t.Errorf("summary = %q, want the image label", got)
	}
	if got := aiFirstPromptSummary("look", refs, "/w"); got != "look" {
		t.Errorf("summary = %q, want the text", got)
	}
}
