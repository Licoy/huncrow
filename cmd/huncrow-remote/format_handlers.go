package main

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"slices"

	"github.com/Licoy/huncrow/internal/format"
	"github.com/Licoy/huncrow/internal/remoteproto"
	"github.com/Licoy/huncrow/internal/settings"
)

func toSettingsFormatter(dto remoteproto.FormatterDTO) settings.Formatter {
	return settings.Formatter{
		Command:   slices.Clone(dto.Command),
		Languages: slices.Clone(dto.Languages),
		FileTypes: slices.Clone(dto.FileTypes),
		Env:       dto.Env,
		Input:     dto.Input,
		Disabled:  dto.Disabled,
	}
}

func (cs *clientSession) handleFormatLook(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.FormatLookParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode format/look: %v", err)
	}
	if err := cs.server.checkWorkspaceRestricted(p.WorkspaceID); err != nil {
		return nil, err
	}
	wsRoot := expandTilde(p.Workspace, cs.server.homeDir)
	if wsRoot == "" && p.WorkspaceID != "" {
		ws, err := cs.server.getWorkspace(p.WorkspaceID)
		if err != nil {
			return nil, err
		}
		wsRoot = ws.ws.Root()
	}
	f := toSettingsFormatter(p.Formatter)
	if field, err := f.Validate(); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "invalid formatter %s: %v", field, err)
	}
	env := mergeEnv(cs.server.loginEnv(ctx), p.Env, nil)
	resolved, err := format.Look(env, wsRoot, f)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, remoteproto.NewRPCError(remoteproto.CodeNotFound, err.Error())
		}
		return nil, mapFSError(err)
	}
	return remoteproto.FormatLookResult{Path: resolved}, nil
}

func (cs *clientSession) handleFormatRun(ctx context.Context, raw json.RawMessage) (any, error) {
	var p remoteproto.FormatRunParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "decode format/run: %v", err)
	}
	if err := cs.server.checkWorkspaceRestricted(p.WorkspaceID); err != nil {
		return nil, err
	}

	wsRoot := expandTilde(p.Workspace, cs.server.homeDir)
	if wsRoot == "" {
		wsRoot = expandTilde(p.Dir, cs.server.homeDir)
	}
	if wsRoot == "" && p.WorkspaceID != "" {
		ws, err := cs.server.getWorkspace(p.WorkspaceID)
		if err != nil {
			return nil, err
		}
		wsRoot = ws.ws.Root()
	}

	var f settings.Formatter
	if p.Formatter != nil {
		f = toSettingsFormatter(*p.Formatter)
	} else if p.Command != "" {
		f = settings.Formatter{
			Command: append([]string{p.Command}, p.Args...),
			Env:     p.Env,
		}
	}
	if field, err := f.Validate(); err != nil {
		return nil, remoteproto.NewRPCErrorf(remoteproto.CodeInvalidParams, "invalid formatter %s: %v", field, err)
	}

	text := p.Text
	if text == "" && len(p.Stdin) > 0 {
		text = string(p.Stdin)
	}
	name := p.Name
	if name == "" && len(f.Command) > 0 {
		name = f.Command[0]
	}

	env := mergeEnv(cs.server.loginEnv(ctx), p.EnvList, nil)
	out, err := format.Run(ctx, format.Job{
		Name:         name,
		Formatter:    f,
		Path:         expandTilde(p.Path, cs.server.homeDir),
		Workspace:    wsRoot,
		Text:         text,
		TabSize:      p.TabSize,
		InsertSpaces: p.InsertSpaces,
		Env:          env,
	})
	if err == nil {
		return remoteproto.FormatRunResult{
			Stdout:   []byte(out),
			Text:     out,
			ExitCode: 0,
		}, nil
	}
	if ctx.Err() != nil {
		return nil, remoteproto.NewRPCError(remoteproto.CodeCanceled, ctx.Err().Error())
	}
	if runErr, ok := errors.AsType[*format.RunError](err); ok {
		if errors.Is(runErr, exec.ErrNotFound) {
			return nil, remoteproto.NewRPCError(remoteproto.CodeNotFound, runErr.Error())
		}
		errMsg := ""
		if runErr.Err != nil {
			errMsg = runErr.Err.Error()
		} else {
			errMsg = runErr.Error()
		}
		return remoteproto.FormatRunResult{
			Stderr:      []byte(runErr.Stderr),
			ExitCode:    runErr.ExitCode,
			Error:       errMsg,
			EmptyOutput: errors.Is(runErr, format.ErrEmptyOutput),
		}, nil
	}
	return nil, mapFSError(err)
}
