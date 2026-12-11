package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"scriptpanel/internal/settings"
)

func request(t *testing.T, s *Server, method, path, body, origin string, cookie *http.Cookie, want int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://panel.test"+path, strings.NewReader(body))
	if method == "POST" {
		req.Header.Set("Content-Type", "application/json")
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("%s %s: expected %d, got %d: %s", method, path, want, w.Code, w.Body.String())
	}
	return w
}

func testServer(t *testing.T, paths []string) *Server {
	t.Helper()
	s, err := New(settings.Config{Web: settings.WebConfig{Password: "test-secret"}, Lang: "en", UILocale: "en"}, paths, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func login(t *testing.T, s *Server) *http.Cookie {
	t.Helper()
	w := request(t, s, "POST", "/api/login", `{"username":"admin","password":"test-secret"}`, "https://panel.test", nil, 200)
	c := w.Result().Cookies()[0]
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode {
		t.Fatalf("unsafe session cookie flags")
	}
	return c
}

func TestWebSessionAndOrigin(t *testing.T) {
	s := testServer(t, nil)
	for _, path := range []string{"/api/sources", "/api/files", "/api/run"} {
		request(t, s, "GET", path, "", "", nil, 401)
	}
	request(t, s, "POST", "/api/login", `{"username":"admin","password":"wrong"}`, "", nil, 401)
	c := login(t, s)
	request(t, s, "GET", "/api/sources", "", "", c, 200)
	request(t, s, "POST", "/api/logout", "{}", "https://other.test", c, 403)
	request(t, s, "POST", "/api/logout", "{}", "https://panel.test", c, 200)
	request(t, s, "GET", "/api/files", "", "", c, 401)
	c = login(t, s)
	s.sessions[c.Value] = time.Now().Add(-time.Minute)
	request(t, s, "GET", "/api/files", "", "", c, 401)
	if _, ok := s.sessions[c.Value]; ok {
		t.Fatal("expired session was retained")
	}
}

func TestWebRunFormCompletionAndCancellation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rule.yaml")
	const rule = `id: forms
functions:
  - id: choose
    steps:
      - id: pick
        fields:
          - key: item
            type: select
            required: true
            default: 9007199254740993
            options: [{label: smaller, value: 9007199254740992}, {label: larger, value: 9007199254740993}]
      - id: finish
        finish: {result: success, message: {expr: 'toString(steps.pick.item)'}}
`
	if err := os.WriteFile(path, []byte(rule), 0600); err != nil {
		t.Fatal(err)
	}
	s := testServer(t, []string{path})
	c := login(t, s)
	sourceID := s.space.Load().sources[0].ID
	request(t, s, "POST", "/api/load", `{"source":"`+sourceID+`"}`, "", c, 200)
	wait := func(status string) runState {
		t.Helper()
		var current runState
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); {
			w := request(t, s, "GET", "/api/run", "", "", c, 200)
			if err := json.Unmarshal(w.Body.Bytes(), &current); err != nil {
				t.Fatal(err)
			}
			if current.Status == status {
				return current
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("wanted %s, got %+v", status, current)
		return current
	}
	start := `{"source":"` + sourceID + `","rule":"forms","function":"choose"}`
	request(t, s, "POST", "/api/run", start, "", c, 200)
	form := wait("waiting")
	if form.Form.Fields[0]["value"] != float64(1) {
		t.Fatalf("default selection lost precision: %+v", form.Form)
	}
	request(t, s, "POST", "/api/run", start, "", c, 409)
	request(t, s, "POST", "/api/answer", `{"id":"`+form.ID+`","step":"pick","values":{"item":9}}`, "", c, 422)
	request(t, s, "POST", "/api/answer", `{"id":"`+form.ID+`","step":"pick","values":{"item":1}}`, "", c, 200)
	if got := wait("success").Message; got != "9007199254740993" {
		t.Fatalf("wrong selection: %s", got)
	}
	request(t, s, "POST", "/api/run", start, "", c, 200)
	form = wait("waiting")
	request(t, s, "POST", "/api/cancel", `{"id":"`+form.ID+`"}`, "", c, 200)
	wait("cancelled")
	request(t, s, "POST", "/api/answer", `{"id":"`+form.ID+`","step":"pick","values":{"item":0}}`, "", c, 409)
}

func TestWebSettingsSaveSelectedFileAndRefreshSources(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chosen.json")
	const data = `{"web":{"password":"web-private"},"githubToken":"old-private","githubRepository":"owner/old","uiLanguage":"en","future":{"keep":true}}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := settings.LoadFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const token = "new-private"
	checkSafe := func(w *httptest.ResponseRecorder) {
		t.Helper()
		for _, secret := range []string{"web-private", "old-private", token, `"githubToken"`, `"password"`} {
			if strings.Contains(w.Body.String(), secret) {
				t.Fatalf("settings response exposed credentials")
			}
		}
	}
	request(t, s, "GET", "/api/settings", "", "", nil, 401)
	w := request(t, s, "POST", "/api/login", `{"username":"admin","password":"web-private"}`, "", nil, 200)
	c := w.Result().Cookies()[0]
	checkSafe(request(t, s, "GET", "/api/settings", "", "", c, 200))
	oldSourceID := s.space.Load().sources[0].ID
	w = request(t, s, "POST", "/api/settings", `{"ruleDirectory":"rules","githubRepository":"owner/new","githubToken":"","uiLanguage":"zh"}`, "", c, 200)
	checkSafe(w)
	if !strings.Contains(w.Body.String(), `"locale":"zh"`) || !strings.Contains(w.Body.String(), `"tokenConfigured":true`) {
		t.Fatalf("settings are not active: %s", w.Body.String())
	}
	sources := request(t, s, "GET", "/api/sources", "", "", c, 200).Body.String()
	if !strings.Contains(sources, "owner/new") || strings.Contains(sources, "owner/old") {
		t.Fatalf("stale sources: %s", sources)
	}
	request(t, s, "POST", "/api/load", `{"source":"`+oldSourceID+`"}`, "", c, 404)
	read := func() settings.Config {
		t.Helper()
		got, err := settings.LoadFrom(path)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read(); got.GitHubToken != "old-private" || got.RuleDirectory != filepath.Join(dir, "rules") || got.UILocale != "zh" {
		t.Fatal("explicit file, relative rule path or retained token incorrect")
	}
	checkSafe(request(t, s, "POST", "/api/settings", `{"githubToken":"new-private"}`, "", c, 200))
	if read().GitHubToken != token {
		t.Fatal("token not replaced")
	}
	checkSafe(request(t, s, "POST", "/api/settings", `{"clearGitHubToken":true}`, "", c, 200))
	if read().GitHubToken != "" {
		t.Fatal("token not cleared")
	}
	after, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(after), `"keep": true`) || !strings.Contains(string(after), "web-private") {
		t.Fatal("unrelated settings were changed")
	}
}
