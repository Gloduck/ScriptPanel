package main

import (
	"slices"
	"strings"
	"testing"
)

func TestLinuxMountPlaces(t *testing.T) {
	const mounts = `21 1 8:1 / / rw - ext4 /dev/sda1 rw
22 21 8:2 / /data rw - ext4 /dev/sdb1 rw
23 21 8:3 / /run/media/u/Work\040Disk rw - vfat /dev/sdc1 rw
24 21 0:1 / /home/u/shared-drives rw - fuse shared rw
25 21 0:1 / /mnt/share rw - cifs //host/share rw
26 21 0:1 / /mnt/share rw - cifs //host/share rw
27 21 0:2 / /proc rw - proc proc rw
28 21 8:1 /etc/hosts /etc/hosts rw - ext4 /dev/sda1 rw
29 21 0:1 / /home/unrelated/share rw - fuse shared rw`
	got := linuxMountPlaces(strings.NewReader(mounts), "/home/u")
	want := []string{"/data", "/home/u/shared-drives", "/mnt/share", "/run/media/u/Work Disk"}
	if !slices.Equal(got, want) {
		t.Fatalf("位置菜单列出 %q，期望 %q", got, want)
	}
}
