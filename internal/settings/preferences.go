package settings

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"scriptpanel/internal/engine"
	"scriptpanel/internal/logging"
)

type Preferences struct {
	UILanguage         string `json:"uiLanguage"`
	LogLevel           string `json:"logLevel"`
	RuleDirectory      string `json:"ruleDirectory"`
	GitHubToken        string `json:"githubToken"`
	GitHubRepository   string `json:"githubRepository"`
	GitHubProxy        string `json:"githubProxy"`
	GitHubProxyPrivate bool   `json:"githubProxyPrivate"`
}

func PreferencesPath() (string, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Abs(filepath.Join(root, "ScriptPanel", configName))
}

func (p *Preferences) normalize() error {
	level, err := logging.NormalizeLevel(p.LogLevel)
	if err != nil {
		return err
	}
	p.LogLevel = level
	p.GitHubProxy, err = engine.NormalizeGitHubProxy(p.GitHubProxy)
	if err != nil {
		return err
	}
	p.GitHubToken = strings.TrimSpace(p.GitHubToken)
	p.GitHubRepository = strings.TrimSpace(p.GitHubRepository)
	if p.GitHubRepository != "" {
		if _, err := engine.GitHubSource(p.GitHubRepository); err != nil {
			return fmt.Errorf("invalid GitHub repository: expected a repository name, owner/repo, or a GitHub HTTPS URL, optionally with @branch or @tag")
		}
	}
	return nil
}

// SavePreferences 把编辑过的设置写到软件旁，保留当前配置中的其他字段。
func (cfg Config) SavePreferences(edited Preferences) (Config, error) {
	if cfg.sidecar == "" {
		return Config{}, fmt.Errorf("missing configuration path beside the application")
	}
	if err := edited.normalize(); err != nil {
		return Config{}, err
	}
	file, err := selectConfig(cfg.sidecar)
	if err != nil {
		return Config{}, err
	}
	current, err := file.effective(cfg.sidecar)
	if err != nil {
		return Config{}, err
	}
	fields := map[string]json.RawMessage{}
	if file.data != nil {
		if err := json.Unmarshal(file.data, &fields); err != nil {
			return Config{}, err
		}
	}
	remove := func(key string) {
		for existing := range fields {
			if strings.EqualFold(existing, key) {
				delete(fields, existing)
			}
		}
	}
	remove("repository")
	set := func(key string, value any) {
		// JSON 读取兼容字段名大小写。修改字段时一并替换原有拼法。
		remove(key)
		fields[key], _ = json.Marshal(value)
	}
	if edited.LogLevel != cfg.LogLevel {
		set("logLevel", edited.LogLevel)
	}
	if edited.UILanguage != cfg.UILanguage {
		set("uiLanguage", edited.UILanguage)
	}
	if edited.GitHubRepository != cfg.GitHubRepository {
		set("githubRepository", edited.GitHubRepository)
	}
	if edited.GitHubToken != cfg.GitHubToken {
		set("githubToken", edited.GitHubToken)
	}
	if edited.GitHubProxy != cfg.GitHubProxy {
		set("githubProxy", edited.GitHubProxy)
	}
	if edited.GitHubProxyPrivate != cfg.GitHubProxyPrivate {
		set("githubProxyPrivate", edited.GitHubProxyPrivate)
	}
	if edited.RuleDirectory != cfg.RuleDirectory {
		set("ruleDirectory", edited.RuleDirectory)
	} else if dir := file.values.RuleDirectory; file.path != cfg.sidecar && dir != "" && !filepath.IsAbs(dir) {
		// 用户配置转存到软件旁时，相对路径仍指向原来的目录。
		rebased, err := filepath.Rel(filepath.Dir(cfg.sidecar), current.RuleDirectory)
		if err != nil {
			rebased = current.RuleDirectory // Windows 跨卷没有相对路径。
		}
		set("ruleDirectory", rebased)
	}
	data, err := json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return Config{}, err
	}
	next, err := parseConfigFile(cfg.sidecar, data)
	if err != nil {
		return Config{}, err
	}
	result, err := next.effective(cfg.sidecar)
	if err != nil {
		return Config{}, err
	}
	if err := writeConfigFile(cfg.sidecar, append(data, '\n')); err != nil {
		return Config{}, err
	}
	return result, nil
}

func writeConfigFile(path string, data []byte) error {
	// 同目录临时文件创建时即为 0600，完整写入后再替换目标。
	f, err := os.CreateTemp(filepath.Dir(path), ".scriptpanel-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
