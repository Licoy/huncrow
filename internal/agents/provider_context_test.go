package agents

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/llm"
)

func TestProviderWorkspaceContext(t *testing.T) {
	agent := providerServer(t, func(w http.ResponseWriter, r *http.Request, req providerTestRequest) {
		if r.Header.Get("Authorization") != "" || len(req.Messages) != 2 {
			t.Error("unexpected auth or messages")
		}
		msg := req.Messages[1].Content
		const want = "prompt\n\nFile \"a\":\nunsaved abc\n\nEditor selection in \"a\", lines 2-3:\nxyz\n\n" +
			"Active editor: \"a\", cursor on line 4. Read the file only if needed.\n\nDirectory \".\""
		if msg != want {
			t.Errorf("prompt content = %q, want %q", msg, want)
		}
		fmt.Fprint(w, providerDone)
	})
	svc, host, chat := providerFixture(t, agent)
	refs := []Ref{
		{Kind: RefFile, Path: host.path},
		{Kind: RefSelection, Path: host.path, StartLine: 2, EndLine: 3, Text: "xyz"},
		{Kind: RefFile, Path: host.path, StartLine: 4, Implicit: true},
		{Kind: RefProject, Path: filepath.Dir(host.path)},
	}
	blocks, err := Blocks(refs, chat.Agent.AgentCapabilities.PromptCapabilities, nil)
	if err != nil {
		t.Fatal(err)
	}
	if stop, err := svc.Prompt(t.Context(), chat.ID, append([]acp.ContentBlock{acp.TextBlock("prompt")}, blocks...)); err != nil || stop != acp.StopEndTurn {
		t.Fatalf("prompt = %q, %v", stop, err)
	}
}

func TestProviderRejectsUnsafeInput(t *testing.T) {
	agent := providerServer(t, func(http.ResponseWriter, *http.Request, providerTestRequest) {
		t.Error("unsafe input reached provider")
	})
	svc, host, chat := providerFixture(t, agent)
	root := filepath.Dir(host.path)
	outside := filepath.Join(t.TempDir(), "external")
	binary := filepath.Join(root, "binary")
	large := filepath.Join(root, "large")
	for path, text := range map[string]string{outside: "private", binary: "not\x00text", large: strings.Repeat("x", maxEmbeddedFileBytes+1)} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		block acp.ContentBlock
		want  error
	}{
		{acp.ResourceLinkBlock(outside), fsutil.ErrOutside},
		{acp.EmbeddedTextBlock(outside, "private"), fsutil.ErrOutside},
		{acp.TextBlock(FormatIDEContext(Ref{Kind: RefSelection, Path: outside, Text: "secret", StartLine: 1, EndLine: 1}, root)), fsutil.ErrOutside},
		{acp.ContentBlock{Type: "resource_link", URI: "https://invalid.example/file"}, fsutil.ErrOutside},
		{acp.ResourceLinkBlock(binary), ErrProviderInvalidText},
		{acp.ResourceLinkBlock(large), ErrProviderFileTooLarge},
		{acp.TextBlock("bad\xff"), ErrProviderInvalidText},
		{acp.ContentBlock{Type: "image"}, acp.ErrNotSupported},
	} {
		if _, err := svc.Prompt(t.Context(), chat.ID, []acp.ContentBlock{tt.block}); !errors.Is(err, tt.want) {
			t.Errorf("%s = %v, want %v", tt.block.Type, err, tt.want)
		}
	}
}

func TestProviderToolBoundaries(t *testing.T) {
	agent := providerServer(t, func(http.ResponseWriter, *http.Request, providerTestRequest) {
		t.Error("tool validation must not make a request")
	})
	svc, host, chat := providerFixture(t, agent)
	p := svc.chats[chat.ID].provider
	root := filepath.Dir(host.path)
	if err := os.WriteFile(filepath.Join(root, "ambiguous"), []byte("aaa"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ name, args, want string }{
		{"read_file", `{"path":"../secret"}`, "relative workspace"},
		{"read_file", `{"path":"."}`, "regular files"},
		{"read_file", `{"path":"missing"}`, "not found"},
		{"write_file", `{"path":"a","content":null}`, "invalid arguments"},
		{"write_file", `{"path":"a","content":"a\u0000b"}`, "UTF-8"},
		{"edit_file", `{"path":"ambiguous","old_text":"aa","new_text":"b"}`, "exactly once"},
		{"edit_file", `{"path":"a","old_text":"","new_text":"b"}`, "exactly once"},
		{"edit_file", `{"path":"a","old_text":"z","new_text":"b"}`, "exactly once"},
		{"delete_file", `{"path":"a"}`, "unknown tool"},
		{"run_command", `{"command":"ignored"}`, "unknown tool"},
	} {
		result, err := p.tool(t.Context(), llm.ToolCall{ID: "call", Name: tt.name, Arguments: tt.args})
		if err != nil || !result.IsError || !strings.Contains(result.Text, tt.want) || strings.Contains(result.Text, root) {
			t.Errorf("%s(%s) = %+v, %v", tt.name, tt.args, result, err)
		}
	}
	for range len(host.events) {
		if _, ok := (<-host.events).(EventUpdate); !ok {
			t.Fatal("invalid tool requested approval or wrote a file")
		}
	}
	assertServiceDiskFile(t, host.path, "disk abc", 0o600)
	assertServiceDiskFile(t, filepath.Join(root, "ambiguous"), "aaa", 0o600)
}

func TestProviderSymlinkBoundary(t *testing.T) {
	agent := providerServer(t, func(http.ResponseWriter, *http.Request, providerTestRequest) {
		t.Error("symlink must not be sent")
	})
	svc, h, chat := providerFixture(t, agent)
	p := svc.chats[chat.ID].provider
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "secret"), []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(filepath.Dir(h.path), "link")
	if err := os.Symlink(other, link); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	block := acp.ResourceLinkBlock(filepath.Join(link, "secret"))
	if _, err := svc.Prompt(t.Context(), chat.ID, []acp.ContentBlock{block}); !errors.Is(err, fsutil.ErrOutside) {
		t.Fatalf("symlink ref = %v", err)
	}
	for _, call := range []llm.ToolCall{
		{ID: "1", Name: "list_directory", Arguments: `{"path":"link"}`},
		{ID: "2", Name: "read_file", Arguments: `{"path":"link/secret"}`},
		{ID: "3", Name: "write_file", Arguments: `{"path":"link/secret","content":"bad"}`},
	} {
		if _, err := p.parseTool(call); !errors.Is(err, fsutil.ErrOutside) {
			t.Fatalf("%s symlink path = %v", call.Name, err)
		}
	}
}

func TestProviderDirectoryLimit(t *testing.T) {
	agent := providerServer(t, func(http.ResponseWriter, *http.Request, providerTestRequest) {
		t.Error("directory tool should be local")
	})
	svc, host, chat := providerFixture(t, agent)
	for i := range providerDirectoryLimit {
		if err := os.WriteFile(filepath.Join(filepath.Dir(host.path), fmt.Sprint(i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	op, err := svc.chats[chat.ID].provider.file(".")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := op.list(); !errors.Is(err, errProviderDirectoryLimit) {
		t.Fatalf("large directory = %v", err)
	}
}
