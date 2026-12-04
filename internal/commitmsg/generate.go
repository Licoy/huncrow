package commitmsg

import (
	"context"
	"errors"
	"path"
	"strings"
	"time"

	"github.com/Licoy/huncrow/internal/gitmulti"
	"github.com/Licoy/huncrow/internal/gitx"
)

const (
	DefaultTimeout    = 90 * time.Second
	MaxPromptBytes    = 64 << 10
	MaxMaterialBytes  = 48 << 10
	MinRepoBytes      = 1 << 10
	MaxRawOutputBytes = 16 << 10
)

// Request describes the commit plan and prompt settings. Keep Targets
// unmodified through Generate, including when sharing them across goroutines.
type Request struct {
	Targets        []gitmulti.Target
	Options        gitx.CommitOptions
	CustomPrompt   string
	IncludeHistory bool
}

// Coverage reports how much of one repository's changes the model receives.
type Coverage struct {
	RepoName                              string
	Files, SummaryOnly, Partial, Unlisted int
}

// Draft holds one shared message and coverage in request order. Treat Coverage
// as read-only once shared across goroutines.
type Draft struct {
	Message  string
	Coverage []Coverage
}

// Generate reads the commit plan and asks the backend for one commit message.
// Git and generation share a single deadline, and errors leave Draft empty.
func Generate(ctx context.Context, req Request, backend TextBackend) (Draft, error) {
	ctx, cancel := context.WithTimeout(ctx, DefaultTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return Draft{}, err
	}
	material, err := collectMaterial(ctx, req)
	if err := generationError(ctx, err); err != nil {
		return Draft{}, err
	}
	prompt, err := buildPrompt(material, req.CustomPrompt)
	if err := generationError(ctx, err); err != nil {
		return Draft{}, err
	}
	if backend == nil {
		return Draft{}, ErrNotConfigured
	}
	raw, err := backend.Generate(ctx, prompt)
	if err != nil {
		err = wrapBackendError(err)
	}
	if err := generationError(ctx, err); err != nil {
		return Draft{}, err
	}
	message, err := parseOutput(raw)
	if err := generationError(ctx, err); err != nil {
		return Draft{}, err
	}
	coverage := make([]Coverage, len(material))
	for i, repo := range material {
		coverage[i] = Coverage{RepoName: repo.name, Files: repo.Files,
			SummaryOnly: repo.SummaryOnly, Partial: repo.Partial, Unlisted: repo.Unlisted}
	}
	return Draft{Message: message, Coverage: coverage}, nil
}

func generationError(ctx context.Context, err error) error {
	canceled := ctx.Err()
	switch {
	case canceled == nil || errors.Is(err, canceled):
		return err
	case err == nil:
		return canceled
	default:
		return errors.Join(canceled, err)
	}
}

type repoMaterial struct {
	name string
	gitx.CommitDraftContext
}

func collectMaterial(ctx context.Context, req Request) ([]repoMaterial, error) {
	if len(req.Targets) == 0 {
		return nil, gitx.ErrNoCommitChanges
	}
	budget := MaxMaterialBytes / len(req.Targets)
	if budget < MinRepoBytes {
		return nil, ErrInputTooLarge
	}
	for _, target := range req.Targets {
		if target.Repo == nil {
			return nil, gitmulti.ErrNoRepo
		}
	}
	options := gitx.CommitDraftOptions{Commit: req.Options, MaxBytes: budget, IncludeExamples: req.IncludeHistory}
	material := make([]repoMaterial, 0, len(req.Targets))
	for i, target := range req.Targets {
		draft, err := target.Repo.CommitDraftContext(ctx, options)
		if err != nil {
			return nil, &gitReadError{index: i + 1, cause: err}
		}
		material = append(material, repoMaterial{repoName(target), draft})
	}
	return material, nil
}

func repoName(target gitmulti.Target) string {
	name := strings.TrimSpace(target.Name)
	if name == "" {
		name = target.Repo.Root()
	}
	slashed := strings.ReplaceAll(name, "\\", "/")
	windowsVolume := len(slashed) > 2 && slashed[1] == ':' && slashed[2] == '/'
	if path.IsAbs(slashed) || windowsVolume {
		if base := path.Base(slashed); base != "/" {
			return base
		}
		return ""
	}
	return name
}
