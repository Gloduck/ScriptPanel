package main

import (
	"bufio"
	"io"
	"os"
	"slices"
	"strings"
)

func pickerVolumes() []string {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil
	}
	defer f.Close()
	home, _ := os.UserHomeDir()
	return linuxMountPlaces(f, home)
}

func linuxMountPlaces(r io.Reader, home string) []string {
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	var paths []string
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		mount, fs, _ := strings.Cut(scanner.Text(), " - ")
		fields, device := strings.Fields(mount), strings.Fields(fs)
		if len(fields) < 5 || len(device) < 2 {
			continue
		}
		path := unescape.Replace(fields[4])
		// 设备可以挂在 /data 等自定义位置。绑定挂载和共享盘则按用户常用位置收录。
		isDisk := fields[3] == "/" && strings.HasPrefix(device[1], "/dev/") && !strings.HasPrefix(device[1], "/dev/loop")
		if path == "/" || !(isDisk || path == "/mnt" || strings.HasPrefix(path, "/mnt/") ||
			strings.HasPrefix(path, "/media/") || strings.HasPrefix(path, "/run/media/") ||
			(home != "" && home != "/" && strings.HasPrefix(path, home+"/"))) {
			continue
		}
		paths = append(paths, path)
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}
