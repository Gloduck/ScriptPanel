//go:build !windows

package webui

func volumeRoots() []string { return []string{"/"} }
