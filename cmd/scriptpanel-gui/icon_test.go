package main

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"image/png"
	"os"
	"testing"
)

func TestApplicationIconAssets(t *testing.T) {
	config, err := png.DecodeConfig(bytes.NewReader(applicationIcon))
	if err != nil || config.Width < 64 || config.Width != config.Height {
		t.Fatalf("应用图标 PNG 无效：%+v，%v", config, err)
	}
	icon, err := os.ReadFile("assets/scriptpanel.icns")
	if err != nil {
		t.Fatal(err)
	}
	if len(icon) < 16 || string(icon[:4]) != "icns" || int(binary.BigEndian.Uint32(icon[4:8])) != len(icon) {
		t.Fatal("macOS 图标文件头无效")
	}
	plist, err := os.ReadFile("assets/Info.plist")
	if err != nil || !bytes.Contains(plist, []byte("CFBundleIconFile")) || !bytes.Contains(plist, []byte("scriptpanel.icns")) {
		t.Fatalf("macOS 应用包未引用图标：%v", err)
	}
	win, err := pe.Open("icon_windows_amd64.syso")
	if err != nil {
		t.Fatal(err)
	}
	defer win.Close()
	res := win.Section(".rsrc")
	if win.Machine != pe.IMAGE_FILE_MACHINE_AMD64 || res == nil || res.Size == 0 {
		t.Fatal("Windows x64 图标资源缺失")
	}
}
