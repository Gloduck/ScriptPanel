package webui

import (
	"net/http"
	"strings"

	"scriptpanel/internal/engine"
	"scriptpanel/internal/i18n"
	"scriptpanel/internal/logging"
	"scriptpanel/internal/settings"
)

func publicSettings(cfg settings.Config) map[string]any {
	selected := ""
	if cfg.UILanguage != "" {
		selected = i18n.Resolve(cfg.UILanguage)
	}
	return map[string]any{
		"ruleDirectory": cfg.RuleDirectory, "githubRepository": cfg.GitHubRepository,
		"tokenConfigured": cfg.GitHubToken != "", "githubProxy": cfg.GitHubProxy, "githubProxyPrivate": cfg.GitHubProxyPrivate,
		"logLevel": cfg.LogLevel, "uiLanguage": cfg.UILanguage, "locale": cfg.UILocale,
		"proxyHosts": engine.GitHubProxyHosts(), "logLevels": logging.Names(), "languages": i18n.Languages(),
		"resolvedUILanguage": selected, "messages": i18n.Messages(cfg.UILocale),
	}
}

func (s *Server) saveSettings(w http.ResponseWriter, r *http.Request) {
	var edit struct {
		RuleDirectory, GitHubRepository, GitHubToken, GitHubProxy *string
		LogLevel, UILanguage                                      *string
		GitHubProxyPrivate                                        *bool
		ClearGitHubToken                                          bool
	}
	if !s.decode(w, r, &edit) {
		return
	}
	if edit.ClearGitHubToken && edit.GitHubToken != nil && strings.TrimSpace(*edit.GitHubToken) != "" {
		s.problem(w, http.StatusBadRequest, "web.error.tokenConflict")
		return
	}
	s.mu.Lock()
	cfg := s.space.Load().cfg
	updated, err := cfg.UpdatePreferences(func(prefs *settings.Preferences) {
		assign := func(target *string, value *string) {
			if value != nil {
				*target = *value
			}
		}
		assign(&prefs.RuleDirectory, edit.RuleDirectory)
		assign(&prefs.GitHubRepository, edit.GitHubRepository)
		assign(&prefs.GitHubProxy, edit.GitHubProxy)
		assign(&prefs.LogLevel, edit.LogLevel)
		assign(&prefs.UILanguage, edit.UILanguage)
		if edit.GitHubProxyPrivate != nil {
			prefs.GitHubProxyPrivate = *edit.GitHubProxyPrivate
		}
		if edit.ClearGitHubToken {
			prefs.GitHubToken = ""
		} else if edit.GitHubToken != nil && strings.TrimSpace(*edit.GitHubToken) != "" {
			prefs.GitHubToken = *edit.GitHubToken
		}
	})
	if err != nil {
		s.mu.Unlock()
		s.log.Logf(logging.Error, "Could not save web preferences: %s", engine.DiagnosticLogText(err))
		s.problem(w, http.StatusBadRequest, "web.error.saveSettings")
		return
	}
	// 规则语言及监听、登录参数属于本次启动；编辑偏好不会切换运行中的服务账户。
	updated.Web, updated.Lang = cfg.Web, cfg.Lang
	if edit.LogLevel == nil {
		updated.LogLevel = cfg.LogLevel
	}
	if edit.UILanguage == nil {
		updated.UILocale = cfg.UILocale
	}
	_ = s.log.SetLevel(updated.LogLevel)
	s.space.Store(newWorkspace(updated, s.overrides))
	s.loaded = map[string][]engine.Rule{}
	s.mu.Unlock()
	reply(w, publicSettings(updated))
}
