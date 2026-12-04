package main

import (
	"fmt"
	"runtime"

	"github.com/Licoy/huncrow/internal/remoteproto"
)

// Version is injected at release build time via:
// -ldflags "-X main.Version=<version>".
// Application versions are maintained solely in mygo.json and never hardcoded here.
var Version = "dev"

func versionLine() string {
	return fmt.Sprintf("huncrow-remote %s (protocol %d, %s/%s)", Version, remoteproto.ProtocolVersion, runtime.GOOS, runtime.GOARCH)
}
