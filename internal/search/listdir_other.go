//go:build !darwin && !linux

package search

import "os"

func openListingDir(root *os.Root, name string) (*os.File, error) {
	return root.Open(name)
}
