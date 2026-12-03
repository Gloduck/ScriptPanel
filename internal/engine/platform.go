package engine

import (
	"runtime"
	"slices"
)

func (r Rule) SupportsCurrentPlatform() bool {
	platform := runtime.GOOS
	if platform == "darwin" {
		platform = "macos"
	}
	return len(r.Platforms) == 0 || slices.Contains(r.Platforms, platform)
}
