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

// SavePreferences 更新显式选中的配置或软件旁的配置，保留未编辑的字段。
func (cfg Config) SavePreferences(edited Preferences) (Config, error) {
	return cfg.savePreferences(func(current Preferences) (Preferences, Preferences) {
		return cfg.Preferences, edited
	})
}

// UpdatePreferences 仅修改请求提供的字段，以最新持久化偏好为基础，避免将启动参数写回磁盘。
func (cfg Config) UpdatePreferences(update func(*Preferences)) (Config, error) {
	return cfg.savePreferences(func(current Preferences) (Preferences, Preferences) {
		edited := current
		update(&edited)
		return current, edited
	})
}

func (cfg Config) savePreferences(edit func(Preferences) (Preferences, Preferences)) (Config, error) {
	if cfg.sidecar == "" {
		return Config{}, fmt.Errorf("missing configuration path beside the application")
	}
	read := selectConfig
	if cfg.explicit {
		read = readConfigFile
	}
	file, err := read(cfg.sidecar)
	if err != nil {
		return Config{}, err
	}
	current, err := file.effective(cfg.sidecar)
	if err != nil {
		return Config{}, err
	}
	base, edited := edit(current.Preferences)
	if err := edited.normalize(); err != nil {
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
	if edited.LogLevel != base.LogLevel {
		set("logLevel", edited.LogLevel)
	}
	if edited.UILanguage != base.UILanguage {
		set("uiLanguage", edited.UILanguage)
	}
	if edited.GitHubRepository != base.GitHubRepository {
		set("githubRepository", edited.GitHubRepository)
	}
	if edited.GitHubToken != base.GitHubToken {
		set("githubToken", edited.GitHubToken)
	}
	if edited.GitHubProxy != base.GitHubProxy {
		set("githubProxy", edited.GitHubProxy)
	}
	if edited.GitHubProxyPrivate != base.GitHubProxyPrivate {
		set("githubProxyPrivate", edited.GitHubProxyPrivate)
	}
	if edited.RuleDirectory != base.RuleDirectory {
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
	result.explicit = cfg.explicit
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
