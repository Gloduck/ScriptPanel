// Package webui 通过已认证的浏览器会话操作服务端的规则引擎。
package webui

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"scriptpanel/internal/engine"
	"scriptpanel/internal/i18n"
	"scriptpanel/internal/logging"
	"scriptpanel/internal/settings"
)

//go:embed index.html app.js style.css
var assets embed.FS
var page = template.Must(template.New("index.html").Funcs(template.FuncMap{"text": i18n.Text}).ParseFS(assets, "index.html"))

const sessionCookie = "scriptpanel_session"
const sessionLifetime = 12 * time.Hour

type source struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Kind  string `json:"kind"`
	path  string
}

type workspace struct {
	cfg        settings.Config
	sources    []source
	autoSource string
}

type Server struct {
	space     atomic.Pointer[workspace]
	overrides []string
	log       *logging.Logger
	mux       *http.ServeMux

	mu       sync.Mutex
	sessions map[string]time.Time
	loaded   map[string][]engine.Rule
	run      *execution
	closed   bool
}

// 发布新配置时整体替换此快照，正在加载或执行的请求继续使用原来的语言和凭据。
func newWorkspace(cfg settings.Config, overrides []string) *workspace {
	ws := &workspace{cfg: cfg, sources: []source{}}
	paths := overrides
	if overrides == nil {
		paths = cfg.Sources()
	}
	for _, item := range paths {
		src := source{Label: item, Kind: "local", path: item}
		if resolved := engine.ResolveSource(item); strings.Contains(resolved, "://") {
			src.Kind = "github"
			if overrides == nil {
				src.Label = cfg.GitHubRepository
			}
		}
		// 来源变更后，旧页面不会通过相同槽位启动新来源中的同名工具。
		key := sha256.Sum256([]byte(src.Kind + "\x00" + src.path))
		src.ID = hex.EncodeToString(key[:])
		ws.sources = append(ws.sources, src)
	}
	if overrides != nil && len(ws.sources) == 1 {
		ws.autoSource = ws.sources[0].ID
	}
	return ws
}

func New(cfg settings.Config, overrides []string, log *logging.Logger) (*Server, error) {
	cfg.Web = cfg.Web.Defaults()
	if strings.TrimSpace(cfg.Web.Password) == "" {
		return nil, errors.New("set web.password in the configuration file before starting the web server")
	}
	cfg.UILocale = i18n.Resolve(cfg.UILocale)
	if log == nil {
		log = logging.New(io.Discard, "", 0)
	}
	s := &Server{overrides: overrides, log: log, mux: http.NewServeMux(), sessions: map[string]time.Time{}, loaded: map[string][]engine.Rule{}}
	s.space.Store(newWorkspace(cfg, overrides))
	s.mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := page.Execute(w, s.space.Load().cfg.UILocale); err != nil {
			s.log.Logf(logging.Warn, "Could not render web interface: %s", engine.DiagnosticLogText(err))
		}
	})
	for _, asset := range []string{"app.js", "style.css"} {
		s.mux.HandleFunc("GET /"+asset, func(w http.ResponseWriter, r *http.Request) {
			http.ServeFileFS(w, r, assets, asset)
		})
	}
	s.mux.HandleFunc("GET /api/session", s.session)
	s.mux.HandleFunc("POST /api/login", s.login)
	s.mux.HandleFunc("POST /api/logout", s.logout)
	s.mux.HandleFunc("GET /api/sources", func(w http.ResponseWriter, _ *http.Request) {
		ws := s.space.Load()
		reply(w, map[string]any{"sources": ws.sources, "autoSource": ws.autoSource, "privilege": settings.PrivilegeLabel(ws.cfg.UILocale)})
	})
	s.mux.HandleFunc("GET /api/settings", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, publicSettings(s.space.Load().cfg))
	})
	s.mux.HandleFunc("POST /api/settings", s.saveSettings)
	s.mux.HandleFunc("POST /api/load", s.load)
	s.mux.HandleFunc("GET /api/files", s.files)
	s.mux.HandleFunc("GET /api/run", s.getRun)
	s.mux.HandleFunc("POST /api/run", s.start)
	s.mux.HandleFunc("POST /api/answer", s.answer)
	s.mux.HandleFunc("POST /api/cancel", s.cancel)
	return s, nil
}

func Serve(ctx context.Context, cfg settings.Config, overrides []string, log *logging.Logger, ready func(net.Addr) error) error {
	s, err := New(cfg, overrides, log)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", s.space.Load().cfg.Web.Listen)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
		BaseContext: func(net.Listener) context.Context { return ctx }}
	s.log.Logf(logging.Info, "Web server listening on http://%s", listener.Addr())
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(listener) }()
	if ready != nil {
		if err := ready(listener.Addr()); err != nil {
			_ = server.Close()
			s.Close()
			return err
		}
	}
	select {
	case err = <-stopped:
	case <-ctx.Done():
		deadline, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err = server.Shutdown(deadline)
		cancel()
		if err != nil {
			_ = server.Close()
		}
	}
	s.Close()
	return err
}

// Close 取消当前工作并等待引擎按原有流程完成回滚。
func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	run := s.run
	s.mu.Unlock()
	if run != nil {
		run.cancel()
		<-run.done
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	if strings.HasPrefix(r.URL.Path, "/api/") {
		if !sameOrigin(r) {
			s.problem(w, http.StatusForbidden, "web.error.origin")
			return
		}
		if r.URL.Path != "/api/login" && r.URL.Path != "/api/session" && !s.authenticated(r) {
			s.problem(w, http.StatusUnauthorized, "web.error.signIn")
			return
		}
		if r.Method == http.MethodPost {
			media, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
			if !strings.EqualFold(strings.TrimSpace(media), "application/json") {
				s.problem(w, http.StatusUnsupportedMediaType, "web.error.contentType")
				return
			}
		}
	}
	s.mux.ServeHTTP(w, r)
}

func sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" || site == "same-site" {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	// TLS 终止反代可保留原始 Host；不使用客户端可伪造的转发主机头。
	return err == nil && (u.Scheme == "https" || (r.TLS == nil && u.Scheme == "http")) &&
		strings.EqualFold(u.Host, r.Host) && u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == ""
}

// 入口已校验 Origin 和 Host，反代后的 HTTPS 登录同样签发 Secure cookie。
func secureRequest(r *http.Request) bool {
	return r.TLS != nil || strings.HasPrefix(r.Header.Get("Origin"), "https://")
}

func reply(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(value)
}

func (s *Server) problem(w http.ResponseWriter, code int, key string) {
	apiError(w, code, i18n.Text(s.space.Load().cfg.UILocale, key))
}

func apiError(w http.ResponseWriter, code int, text string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": text})
}

func (s *Server) decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
	if err := dec.Decode(dst); err != nil || dec.Decode(new(any)) != io.EOF {
		s.problem(w, http.StatusBadRequest, "web.error.json")
		return false
	}
	return true
}

func (s *Server) authenticated(r *http.Request) bool {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Now().Before(s.sessions[cookie.Value]) {
		return true
	}
	delete(s.sessions, cookie.Value)
	return false
}

func (s *Server) session(w http.ResponseWriter, r *http.Request) {
	s.replySession(w, s.authenticated(r))
}

func (s *Server) replySession(w http.ResponseWriter, authenticated bool) {
	locale := s.space.Load().cfg.UILocale
	reply(w, map[string]any{"authenticated": authenticated, "locale": locale, "messages": i18n.Messages(locale)})
}

func randomID() (string, error) {
	var b [32]byte
	_, err := rand.Read(b[:])
	return hex.EncodeToString(b[:]), err
}

func matchesCredential(got, want string) int {
	a, b := sha256.Sum256([]byte(got)), sha256.Sum256([]byte(want))
	return subtle.ConstantTimeCompare(a[:], b[:])
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req struct{ Username, Password string }
	if !s.decode(w, r, &req) {
		return
	}
	web := s.space.Load().cfg.Web
	if matchesCredential(req.Username, web.Username)&matchesCredential(req.Password, web.Password) != 1 {
		s.problem(w, http.StatusUnauthorized, "web.error.credentials")
		return
	}
	id, err := randomID()
	if err != nil {
		s.problem(w, http.StatusInternalServerError, "web.error.session")
		return
	}
	now := time.Now()
	s.mu.Lock()
	if old, err := r.Cookie(sessionCookie); err == nil {
		delete(s.sessions, old.Value)
	}
	for key, expires := range s.sessions {
		if !expires.After(now) {
			delete(s.sessions, key)
		}
	}
	s.sessions[id] = now.Add(sessionLifetime)
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: id, Path: "/", HttpOnly: true, Secure: secureRequest(r), SameSite: http.SameSiteStrictMode, MaxAge: int(sessionLifetime.Seconds())})
	s.replySession(w, true)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.mu.Lock()
		delete(s.sessions, c.Value)
		s.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1, HttpOnly: true, Secure: secureRequest(r), SameSite: http.SameSiteStrictMode})
	reply(w, map[string]any{"authenticated": false})
}

func (s *Server) load(w http.ResponseWriter, r *http.Request) {
	var req struct{ Source string }
	if !s.decode(w, r, &req) {
		return
	}
	ws := s.space.Load()
	cfg := ws.cfg
	for _, src := range ws.sources {
		if src.ID != req.Source {
			continue
		}
		access := engine.GitHubAccess{Token: cfg.GitHubToken, Proxy: cfg.GitHubProxy, ProxyPrivate: cfg.GitHubProxyPrivate}
		result := access.LoadSources(r.Context(), []string{src.path})
		if r.Context().Err() != nil {
			return
		}
		for _, issue := range result.Issues {
			s.log.Logf(logging.Error, logging.LoadRulesError, engine.DiagnosticLogText(issue))
		}
		s.mu.Lock()
		if s.space.Load() != ws {
			s.mu.Unlock()
			s.problem(w, http.StatusConflict, "web.error.sourceChanged")
			return
		}
		s.loaded[src.ID] = result.Rules
		s.mu.Unlock()
		if result.Loaded == 0 {
			if len(result.Issues) > 0 {
				apiError(w, http.StatusUnprocessableEntity, engine.DiagnosticTextForLocale(result.Issues[0], cfg.UILocale))
			} else {
				s.problem(w, http.StatusUnprocessableEntity, "main.load_failed")
			}
			return
		}
		items := make([]map[string]any, 0, len(result.Rules))
		for _, rule := range result.Rules {
			functions := make([]map[string]string, 0, len(rule.Functions))
			for _, group := range rule.FunctionGroups() {
				for _, f := range group.Functions {
					functions = append(functions, map[string]string{"id": f.ID, "title": engine.Localized(f.Title, cfg.Lang), "group": group.Name})
				}
			}
			items = append(items, map[string]any{"id": rule.ID, "icon": rule.Icon, "title": engine.Localized(rule.Title, cfg.Lang), "description": engine.Localized(rule.Description, cfg.Lang), "functions": functions})
		}
		reply(w, map[string]any{"rules": items})
		return
	}
	s.problem(w, http.StatusNotFound, "web.error.source")
}
