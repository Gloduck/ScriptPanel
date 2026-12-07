package main

import "golang.org/x/sys/windows"

func pickerVolumes() []string {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	var roots []string
	for letter := 'A'; letter <= 'Z'; letter++ {
		if mask&(1<<(letter-'A')) != 0 {
			roots = append(roots, string(letter)+`:\`)
		}
	}
	return roots
}
