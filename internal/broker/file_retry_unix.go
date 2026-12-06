//go:build !windows

package broker

func isTransientReadError(error) bool   { return false }
func isTransientRenameError(error) bool { return false }
