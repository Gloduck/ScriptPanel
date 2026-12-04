package main

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"scriptpanel/internal/settings"
)

type tokenRetryTransport func(*http.Request) (*http.Response, error)

func (f tokenRetryTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type authTestDriver struct {
	fyne.Driver
	callbacks chan func()
}

func (d authTestDriver) DoFromGoroutine(fn func(), wait bool) {
	if !wait {
		d.callbacks <- fn
		return
	}
	done := make(chan struct{})
	d.callbacks <- func() {
		defer close(done)
		fn()
	}
	<-done
}

type authTestApp struct {
	fyne.App
	driver authTestDriver
}

func (a authTestApp) Driver() fyne.Driver { return a.driver }

func TestPrivateRuleRetriesOnceAndOnlySavesOnSuccess(t *testing.T) {
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	const entered = "synthetic-user-token"
	for _, tc := range []struct {
		name, proxy            string
		save, success, private bool
	}{
		{"once", "gh-proxy.org", false, true, false},
		{"saved", "", true, true, false},
		{"explicit-private-proxy", "v6.gh-proxy.org", true, true, true},
		{"rejected", "", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "scriptpanel.json")
			initial := fmt.Sprintf(`{"lang":"en","githubProxy":%q,"githubProxyPrivate":%t}`, tc.proxy, tc.private)
			if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := settings.LoadForExecutable(filepath.Join(dir, "scriptpanel-gui"))
			if err != nil {
				t.Fatal(err)
			}
			a := test.NewApp()
			defer a.Quit()
			w := a.NewWindow("ScriptPanel")
			defer w.Close()
			d := &desktop{window: w, cfg: cfg, lang: "en", selected: -1, singleFile: true}
			w.SetContent(d.content())
			w.Resize(fyne.NewSize(760, 540))
			w.Show()
			driver := authTestDriver{Driver: a.Driver(), callbacks: make(chan func(), 32)}
			fyne.SetCurrentApp(authTestApp{App: a, driver: driver})
			defer fyne.SetCurrentApp(a)
			complete := func() {
				t.Helper()
				select {
				case callback := <-driver.callbacks:
					callback()
				case <-time.After(4 * time.Second):
					t.Fatal("未收到来源加载结果")
				}
			}

			old := http.DefaultTransport
			defer func() { http.DefaultTransport = old }()
			http.DefaultTransport = tokenRetryTransport(func(req *http.Request) (*http.Response, error) {
				expectedHost := "api.github.com"
				if tc.proxy != "" && (tc.private || req.Header.Get("Authorization") == "") {
					expectedHost = tc.proxy
					if !strings.HasPrefix(req.URL.Path, "/https://api.github.com/repos/team/project/") {
						return nil, fmt.Errorf("代理未保留 API 路径")
					}
				}
				if req.URL.Host != expectedHost {
					return nil, fmt.Errorf("unexpected fixture host: %s", req.URL.Host)
				}
				code := 200
				body := ""
				switch auth := req.Header.Get("Authorization"); auth {
				case "":
					code, body = 404, `{}`
				case "Bearer " + entered:
					if !tc.success {
						code, body = 401, `{}`
						break
					}
					switch strings.TrimPrefix(req.URL.Path, "/https://api.github.com") {
					case "/repos/team/project":
						body = `{"private":true,"visibility":"private"}`
					case "/repos/team/project/commits":
						body = `[{"commit":{"tree":{"sha":"root"}}}]`
					case "/repos/team/project/git/trees/root":
						body = `{"tree":[{"path":"private.yaml","mode":"100644","type":"blob","sha":"item"}]}`
					case "/repos/team/project/git/blobs/item":
						body = "id: private\nfunctions: []"
						if tc.private {
							body = fmt.Sprintf(`{"encoding":"base64","content":%q}`, base64.StdEncoding.EncodeToString([]byte(body)))
						}
					default:
						return nil, fmt.Errorf("unexpected fixture request: %s", req.URL.Path)
					}
				default:
					return nil, fmt.Errorf("unexpected fixture credential")
				}
				return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
			})

			d.loadWithToken("https://github.com/team/project?path=private.yaml", "")
			complete()
			panel := w.Canvas().Overlays().Top()
			token := requirePickerControl(t, panel, func(e *widget.Entry) bool { return e.Password })
			save := requirePickerControl(t, panel, func(c *widget.Check) bool { return true })
			if token.Text != "" || save.Checked {
				t.Fatal("重试窗口不应预填令牌或默认保存")
			}
			token.SetText("  " + entered + "  ")
			save.SetChecked(tc.save)
			test.Tap(requirePickerControl(t, panel, func(b *widget.Button) bool { return b.Text == "Retry" }))
			complete()
			if w.Canvas().Overlays().Top() != nil || token.Text != "" {
				t.Fatal("重试完成后不应重新弹窗或保留输入的令牌")
			}
			if tc.success != (len(d.rules) == 1 && d.rules[0].ID == "private") {
				t.Fatal("重试的加载结果不符合预期")
			}
			if d.authorize.Visible() == tc.success {
				t.Fatal("单窗口只应在授权失败后提供手动重试")
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			persisted := tc.save && tc.success
			if strings.Contains(string(data), entered) != persisted || (d.cfg.GitHubToken == entered) != persisted {
				t.Fatal("只有勾选且验证成功时才能保存令牌")
			}
		})
	}
}
