package macservices

import (
	"slices"
	"testing"
)

func TestNewRequest(t *testing.T) {
	tests := []struct {
		name    string
		message string
		paths   []string
		want    Request
		ok      bool
	}{
		{"open", MessageOpen, []string{"/a", "/b/c.go"}, Request{Paths: []string{"/a", "/b/c.go"}}, true},
		{"new window", MessageOpenNewWindow, []string{"/a"}, Request{Paths: []string{"/a"}, NewWindow: true}, true},
		{"empty paths dropped", MessageOpen, []string{"", "/a", ""}, Request{Paths: []string{"/a"}}, true},
		{"no paths", MessageOpenNewWindow, []string{""}, Request{}, false},
		{"nil paths", MessageOpen, nil, Request{}, false},
		{"unknown message", "openSomewhere", []string{"/a"}, Request{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := newRequest(tt.message, tt.paths)
			if ok != tt.ok || got.NewWindow != tt.want.NewWindow || !slices.Equal(got.Paths, tt.want.Paths) {
				t.Fatalf("newRequest(%q, %q) = %+v, %v; want %+v, %v", tt.message, tt.paths, got, ok, tt.want, tt.ok)
			}
		})
	}
}
