package tools

import (
	"golang.org/x/sys/unix"
)

func groupRunning(group int) (bool, error) {
	list, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", group)
	if err != nil {
		return false, err
	}
	const zombie = 5 // Darwin sys/proc.h, SZOMB
	for _, p := range list {
		if p.Proc.P_stat != zombie {
			return true, nil
		}
	}
	return false, nil
}
