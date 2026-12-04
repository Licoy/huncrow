//go:build linux

package main

import (
	"os"

	"github.com/Licoy/huncrow/internal/remoteproto"
)

func listListeningPorts() ([]remoteproto.ListeningPortDTO, error) {
	var all []remoteproto.ListeningPortDTO
	if data, err := os.ReadFile("/proc/net/tcp"); err == nil {
		all = append(all, parseProcNetTCP(data, false)...)
	}
	if data, err := os.ReadFile("/proc/net/tcp6"); err == nil {
		all = append(all, parseProcNetTCP(data, true)...)
	}
	return deduplicateListeningPorts(all), nil
}
