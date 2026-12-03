package tools

import (
	"os/exec"
	"testing"
)

func TestCheckPathAccessTraverseExtendedACL(t *testing.T) {
	setfacl, err := exec.LookPath("setfacl")
	if err != nil {
		t.Skip("设置 ACL 样例需要 setfacl")
	}
	dir := traverseTempDir(t)
	if data, err := exec.Command(setfacl, "-m", "u:daemon:r--,m::r-x", dir).CombinedOutput(); err != nil {
		t.Fatalf("setfacl：%s, %v", data, err)
	}
	checkTraversal(t, dir, "allUsers", nil)
	checkTraversal(t, dir, "currentUser", true)
	if data, err := exec.Command(setfacl, "-m", "u:daemon:--x,g::--x,m::--x", dir).CombinedOutput(); err != nil {
		t.Fatalf("setfacl：%s, %v", data, err)
	}
	checkTraversal(t, dir, "allUsers", true)
}
