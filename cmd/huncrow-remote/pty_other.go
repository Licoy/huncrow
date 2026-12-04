//go:build !linux && !darwin

package main

import "github.com/Licoy/huncrow/internal/remoteproto"

type ptyStartOptions struct {
	ID         string
	ShellPath  string
	Args       []string
	Dir        string
	Env        []string
	Cols       uint16
	Rows       uint16
	CellWidth  uint16
	CellHeight uint16
}

type ptyExitCallback func(remoteproto.PTYExitNotification)

type remotePTY struct {
	id    string
	shell string
	pid   int
}

func startRemotePTY(_ ptyStartOptions) (*remotePTY, error) {
	return nil, remoteproto.NewRPCError(remoteproto.CodeUnavailable, "pty is not supported on this platform")
}

func (p *remotePTY) Resize(_, _, _, _ uint16) error {
	return remoteproto.NewRPCError(remoteproto.CodeUnavailable, "pty is not supported on this platform")
}

func (p *remotePTY) Attach(_ *remoteproto.Stream, _ ptyExitCallback) {}
func (p *remotePTY) Detach(_ *remoteproto.Stream)                    {}
func (p *remotePTY) Close() error                                    { return nil }
