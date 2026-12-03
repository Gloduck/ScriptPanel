package tools

import (
	"debug/elf"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// 静态 CLI 自身没有动态加载器，读取宿主机常用程序的 ELF 解释器来区分 libc。
func linuxLibc() string {
	for _, program := range []string{"/proc/self/exe", "/bin/sh", "/usr/bin/env"} {
		file, err := elf.Open(program)
		if err != nil {
			continue
		}
		name := ""
		for _, segment := range file.Progs {
			if segment.Type == elf.PT_INTERP {
				data, _ := io.ReadAll(io.LimitReader(segment.Open(), 4096))
				name = string(data)
				break
			}
		}
		file.Close()
		if strings.Contains(name, "ld-musl") {
			return "musl"
		}
		if strings.Contains(name, "ld-linux") || strings.Contains(name, "ld64.so") {
			return "glibc"
		}
	}
	if _, err := os.Stat("/etc/alpine-release"); err == nil {
		return "musl"
	}
	loaders, _ := filepath.Glob("/lib/ld-musl-*.so.1")
	if len(loaders) > 0 {
		return "musl"
	}
	return "glibc"
}
