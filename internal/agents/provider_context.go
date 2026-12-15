package agents

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/llm"
)

func (p *providerChat) input(ctx context.Context, blocks []acp.ContentBlock) (string, error) {
	var text strings.Builder
	for _, block := range blocks {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		part, err := p.block(ctx, block)
		if err != nil {
			return "", err
		}
		if text.Len() > 0 {
			text.WriteString("\n\n")
		}
		if len(part) > providerContextBytes-text.Len() {
			return "", ErrProviderContextLimit
		}
		text.WriteString(part)
	}
	if strings.TrimSpace(text.String()) == "" {
		return "", llm.ErrEmptyText
	}
	return text.String(), ctx.Err()
}

func (p *providerChat) block(ctx context.Context, block acp.ContentBlock) (string, error) {
	switch block.Type {
	case "text":
		if len(block.Text) > providerContextBytes {
			return "", ErrProviderContextLimit
		}
		if !utf8.ValidString(block.Text) || strings.IndexByte(block.Text, 0) >= 0 {
			return "", ErrProviderInvalidText
		}
		if ref, n := parseIDEContextTag(block.Text); n > 0 && n == len(block.Text) {
			return p.editorContext(ref)
		}
		return block.Text, nil
	case "resource_link":
		return p.link(ctx, block.URI)
	case "resource":
		if r := block.Resource; r != nil {
			uri, fragment, _ := strings.Cut(r.URI, "#")
			f, err := p.resource(uri)
			if err != nil {
				return "", err
			}
			if err := checkProviderText(r.Text); err != nil {
				return "", err
			}
			return fmt.Sprintf("File %q %s\n%s", filepath.ToSlash(f.name), fragment, r.Text), nil
		}
	}
	return "", acp.ErrNotSupported
}

// IDE context carries absolute paths for local navigation. Rebuild its
// description using only workspace-relative names for external providers.
func (p *providerChat) editorContext(ref Ref) (string, error) {
	f, err := p.relative(ref.Path)
	if err != nil {
		return "", err
	}
	name := filepath.ToSlash(f.name)
	switch ref.Kind {
	case RefSelection:
		return fmt.Sprintf("Editor selection in %q, lines %d-%d:\n%s", name, ref.StartLine, ref.EndLine, ref.Text), nil
	case RefDiff:
		return fmt.Sprintf("Diff for %q:\n%s", name, ref.Text), nil
	default:
		return fmt.Sprintf("Active editor: %q, cursor on line %d. Read the file only if needed.", name, ref.StartLine), nil
	}
}

func (p *providerChat) relative(path string) (providerFile, error) {
	name, err := filepath.Rel(p.root.Name(), path)
	if err != nil {
		return providerFile{}, fsutil.ErrOutside
	}
	return p.file(name)
}

func (p *providerChat) resource(uri string) (providerFile, error) {
	path, ok := parseSessionFileURI(uri, runtime.GOOS == "windows")
	if !ok {
		return providerFile{}, fsutil.ErrOutside
	}
	return p.relative(path)
}

func (p *providerChat) link(ctx context.Context, uri string) (string, error) {
	f, err := p.resource(uri)
	if err != nil {
		return "", err
	}
	info, err := p.root.Lstat(f.name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if info != nil && info.IsDir() {
		return fmt.Sprintf("Directory %q", filepath.ToSlash(f.name)), nil
	}
	text, err := f.read(ctx)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("File %q:\n%s", filepath.ToSlash(f.name), text), nil
}
