package webui

import "golang.org/x/sys/windows"

func volumeRoots() []string {
	mask, _ := windows.GetLogicalDrives()
	var roots []string
	for letter := 'A'; letter <= 'Z'; letter++ {
		if mask&(1<<(letter-'A')) != 0 {
			roots = append(roots, string(letter)+":\\")
		}
	}
	return roots
}
