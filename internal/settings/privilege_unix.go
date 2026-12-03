//go:build linux || darwin

package settings

import "os"

func IsProcessElevated() (bool, error) { return os.Geteuid() == 0, nil }
