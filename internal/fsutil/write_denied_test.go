package fsutil

import (
	"errors"
	"io/fs"
	"syscall"
	"testing"
)

func TestWriteDenied(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"permission", &fs.PathError{Op: "open", Path: "a.log", Err: fs.ErrPermission}, true},
		{"read-only file system", &fs.PathError{Op: "open", Path: "a.log", Err: syscall.EROFS}, true},
		{"missing", &fs.PathError{Op: "open", Path: "a.log", Err: fs.ErrNotExist}, false},
		{"other", errors.New("boom"), false},
	} {
		if got := WriteDenied(tc.err); got != tc.want {
			t.Errorf("%s: WriteDenied(%v) = %v, want %v", tc.name, tc.err, got, tc.want)
		}
	}
}
