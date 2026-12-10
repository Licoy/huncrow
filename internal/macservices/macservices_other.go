//go:build !darwin || ios

package macservices

func register(func(Request)) error { return nil }
