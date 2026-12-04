package main

import (
	"encoding/base64"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// 只在测试子进程中替换传输层，让配置位置、参数解析和规则加载走 CLI 的实际入口。
type privateRepoTransport struct{}

func (privateRepoTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.String() == "https://cdn.gh-proxy.org/https://raw.githubusercontent.com/example-owner/test-private-rules/main/first.yaml" && r.Header.Get("Authorization") == "" {
		body := "id: first\ntitle: {zh: 私有规则}\nfunctions: [{id: inspect, title: 查看, steps: []}]"
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
	}
	host := "api.github.com"
	path := r.URL.RequestURI()
	usePrivateProxy := os.Getenv("SCRIPTPANEL_TEST_EXPECT_PRIVATE_PROXY") == "1"
	if usePrivateProxy {
		host = "cdn.gh-proxy.org"
		var ok bool
		path, ok = strings.CutPrefix(path, "/https://api.github.com")
		if !ok {
			return nil, fmt.Errorf("代理中的 GitHub API 地址有误")
		}
	}
	if r.Method != http.MethodGet || r.URL.Scheme != "https" || r.URL.Host != host {
		return nil, fmt.Errorf("请求超出模拟 GitHub API 范围")
	}
	if r.Header.Get("Authorization") != "Bearer test-private-access" {
		return nil, fmt.Errorf("私库请求缺少指定的测试令牌")
	}
	if ref := os.Getenv("SCRIPTPANEL_TEST_EXPECT_REF"); ref != "" && strings.HasPrefix(path, "/repos/example-owner/test-private-rules/commits?") {
		if path != "/repos/example-owner/test-private-rules/commits?per_page=1&sha="+url.QueryEscape(ref) {
			return nil, fmt.Errorf("提交查询未使用指定分支或标签")
		}
		path = "/repos/example-owner/test-private-rules/commits?per_page=1"
	}
	var body string
	switch path {
	case "/repos/example-owner/test-private-rules":
		body = `{"private":true,"visibility":"private"}`
	case "/user":
		body = `{"login":"example-owner"}`
	case "/repos/example-owner/test-private-rules/commits?per_page=1",
		"/repos/example-owner/test-private-rules/commits?per_page=1&sha=main":
		body = `[{"commit":{"tree":{"sha":"root"}}}]`
	case "/repos/example-owner/test-private-rules/git/trees/root",
		"/repos/example-owner/test-private-rules/git/trees/root?recursive=1":
		body = `{"tree":[{"type":"blob","mode":"100644","path":"first.yaml","sha":"first"},{"type":"blob","mode":"100644","path":"second.yml","sha":"second"}]}`
	case "/repos/example-owner/test-private-rules/git/blobs/first",
		"/repos/example-owner/test-private-rules/git/blobs/second":
		if !usePrivateProxy && r.Header.Get("Accept") != "application/vnd.github.raw+json" {
			return nil, fmt.Errorf("未请求原始规则正文")
		}
		id := filepath.Base(r.URL.Path)
		body = "id: " + id + "\ntitle: {zh: 私有规则, en: Private rule}\nfunctions: [{id: inspect, title: 查看, steps: []}]"
		if usePrivateProxy {
			body = fmt.Sprintf(`{"encoding":"base64","content":%q}`, base64.StdEncoding.EncodeToString([]byte(body)))
		}
	default:
		return nil, fmt.Errorf("意外的 API 路径 %s", r.URL.Path)
	}
	return &http.Response{
		StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{},
	}, nil
}

func TestPrivateGitHubCLI(t *testing.T) {
	const child = "SCRIPTPANEL_TEST_PRIVATE_GITHUB_CLI"
	if os.Getenv(child) == "1" {
		http.DefaultTransport = privateRepoTransport{}
		if err := execute(flag.Args()); err != nil {
			t.Fatal(err)
		}
		return
	}

	// 配置位于可执行文件旁，工作目录另设，避免访问已有配置或仓库中同名的目录。
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	for _, key := range []string{"XDG_CONFIG_HOME", "HOME", "AppData"} {
		t.Setenv(key, binDir)
	}
	bin := filepath.Join(binDir, filepath.Base(exe))
	if err := os.WriteFile(bin, data, 0700); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, config, flag, ghToken, githubToken, ref string
		single                                        bool
	}{
		{"flag-owner-repo", "example-owner/unused", "example-owner/test-private-rules", "test-private-access", "unused-fallback", "", false},
		{"config-owner-repo", "example-owner/test-private-rules", "", "test-private-access", "", "", false},
		{"config-repo", "test-private-rules", "", "", "test-private-access", "", false},
		{"config-branch", "example-owner/test-private-rules@Feature/菜单", "", "", "test-private-access", "Feature/菜单", false},
		{"flag-tag", "", "test-private-rules@v1.2.3", "", "test-private-access", "v1.2.3", false},
		{"single-blob", "", "https://github.com/example-owner/test-private-rules/blob/main/first.yaml", "", "test-private-access", "", true},
		{"private-proxy", "test-private-rules", "", "test-private-access", "", "", false},
		{"proxy-single", "", "https://github.com/example-owner/test-private-rules/blob/main/first.yaml", "", "", "", true},
		{"single-raw", "", "https://raw.githubusercontent.com/example-owner/test-private-rules/main/first.yaml", "test-private-access", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proxy := ""
			privateProxy := tc.name == "private-proxy"
			if tc.name == "proxy-single" || tc.name == "config-owner-repo" || privateProxy {
				proxy = "cdn.gh-proxy.org"
			}
			cfg := fmt.Sprintf(`{"githubRepository":%q,"githubProxy":%q,"githubProxyPrivate":%t,"lang":"zh"}`, tc.config, proxy, privateProxy)
			if err := os.WriteFile(filepath.Join(binDir, "scriptpanel.json"), []byte(cfg), 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{"-test.run=^TestPrivateGitHubCLI$", "--", "list"}
			if tc.flag != "" {
				args = append(args, "--rules", tc.flag)
			}
			cmd := exec.Command(bin, args...)
			cmd.Dir = t.TempDir()
			cmd.Env = append(os.Environ(), child+"=1", "GH_TOKEN="+tc.ghToken, "GITHUB_TOKEN="+tc.githubToken)
			cmd.Env = append(cmd.Env, "SCRIPTPANEL_TEST_EXPECT_REF="+tc.ref)
			if privateProxy {
				cmd.Env = append(cmd.Env, "SCRIPTPANEL_TEST_EXPECT_PRIVATE_PROXY=1")
			}
			output, err := cmd.CombinedOutput()
			log := string(output)
			if strings.Contains(log, "test-private-access") || strings.Contains(log, "unused-fallback") {
				t.Fatal("输出包含测试令牌")
			}
			if err != nil || !strings.Contains(log, "first  私有规则") || !strings.Contains(log, "inspect  查看") {
				t.Fatalf("list: %v\n%s", err, log)
			}
			if strings.Contains(log, "second  私有规则") == tc.single {
				t.Errorf("返回的规则数量与来源范围不符\n%s", log)
			}
		})
	}
	t.Run("local and default private repository", func(t *testing.T) {
		dir := t.TempDir()
		rule := []byte("id: local\nfunctions: []\n")
		if err := os.WriteFile(filepath.Join(dir, "local.yaml"), rule, 0600); err != nil {
			t.Fatal(err)
		}
		cfg := filepath.Join(dir, "settings.json")
		data := []byte(`{"ruleDirectory":"./local.yaml","githubRepository":"example-owner/test-private-rules","githubToken":"test-private-access","lang":"zh"}`)
		if err := os.WriteFile(cfg, data, 0600); err != nil {
			t.Fatal(err)
		}
		args := []string{"-test.run=^TestPrivateGitHubCLI$", "--", "list", "--config", cfg}
		for _, wantRemoteCount := range []int{2, 0} {
			if wantRemoteCount == 0 {
				args = append(args, "--rules", "./local.yaml")
			}
			cmd := exec.Command(bin, args...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), child+"=1", "GH_TOKEN=", "GITHUB_TOKEN=")
			out, err := cmd.CombinedOutput()
			log := string(out)
			if err != nil || strings.Contains(log, "test-private-access") || !strings.Contains(log, "local  local") {
				t.Fatal("配置规则未加载或输出含测试令牌")
			}
			if strings.Count(log, "  私有规则\n") != wantRemoteCount {
				t.Fatalf("期望从仓库加载 %d 项规则", wantRemoteCount)
			}
		}
	})
}
