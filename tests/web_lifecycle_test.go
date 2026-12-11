package tests

import (
	"context"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestWebBackgroundLifecycle(t *testing.T) {
	f := setup(t)
	config := f.write("web settings.json", `{"web":{"listen":"127.0.0.1:0","password":"fixture-password"},"uiLanguage":"en"}`)
	run := func(action ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		args := append([]string{"--config", config, "web"}, action...)
		cmd := exec.CommandContext(ctx, cli, args...)
		cmd.Dir = f.dir
		// 父命令退出后，后台服务也应已经释放父命令的输出管道。
		cmd.WaitDelay = 2 * time.Second
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("web %v: %v, %s", action, err, out)
		}
		return string(out)
	}
	t.Cleanup(func() { run("stop") })
	inactive := run("status")
	started := run()
	address := regexp.MustCompile(`http://127\.0\.0\.1:[0-9]+`).FindString(started)
	if address == "" || strings.HasSuffix(address, ":0") {
		t.Fatalf("后台启动未报告实际监听地址：%s", started)
	}
	client := &http.Client{Timeout: 3 * time.Second}
	login := func() {
		t.Helper()
		res, err := client.Post(address+"/api/login", "application/json", strings.NewReader(`{"username":"admin","password":"fixture-password"}`))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK || len(res.Cookies()) == 0 {
			t.Fatalf("后台子进程未提供可登录的服务：%s", res.Status)
		}
	}
	login()
	run("start")
	if status := run("status"); !strings.Contains(status, address) {
		t.Fatalf("重复启动后实例地址发生变化：%s", status)
	}
	login()
	run("stop")
	if status := run("status"); status != inactive {
		t.Fatalf("停止服务后状态未恢复：%s", status)
	}
}
