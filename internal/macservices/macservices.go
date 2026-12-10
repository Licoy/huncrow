// Package macservices serves the macOS Services menu items, declared under
// NSServices in mygo.json, that open the files and folders selected in
// Finder or another app.
package macservices

// Messages of the services, as the NSMessage of each NSServices entry names
// the method AppKit calls on the provider.
const (
	MessageOpen          = "openInHuncrow"
	MessageOpenNewWindow = "openInHuncrowNewWindow"
)

// Messages lists every message the provider serves.
var Messages = []string{MessageOpen, MessageOpenNewWindow}

// Request is one invocation of a service.
type Request struct {
	// Paths are the absolute paths of the selected files and folders.
	Paths []string
	// NewWindow asks for a new window rather than the usual routing.
	NewWindow bool
}

// Register makes the application the provider of its services and calls
// handle on the main thread for each invocation. It must run on the main
// thread once the application has started, and does nothing on platforms
// other than macOS.
func Register(handle func(Request)) error { return register(handle) }

// newRequest returns the request of message for the paths on the
// pasteboard, without empty ones; ok is false for an unknown message or
// when no path remains.
func newRequest(message string, paths []string) (req Request, ok bool) {
	switch message {
	case MessageOpen:
	case MessageOpenNewWindow:
		req.NewWindow = true
	default:
		return Request{}, false
	}
	for _, p := range paths {
		if p != "" {
			req.Paths = append(req.Paths, p)
		}
	}
	if len(req.Paths) == 0 {
		return Request{}, false
	}
	return req, true
}
