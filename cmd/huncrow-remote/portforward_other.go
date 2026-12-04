//go:build !linux

package main

import "github.com/Licoy/huncrow/internal/remoteproto"

func listListeningPorts() ([]remoteproto.ListeningPortDTO, error) {
	return nil, nil
}
