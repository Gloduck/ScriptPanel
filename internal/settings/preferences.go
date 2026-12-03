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
	LogLevel      string `json:"logLevel"`
	RuleDirectory string `json:"ruleDirectory"`
	GitHubToken   string `json:"githubToken"`
	Repository    string `json:"repository"`
}

func PreferencesPath() (string, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "ScriptPanel", "settings.json"), nil
}

func (p *Preferences) normalize() error {
	level, err := logging.NormalizeLevel(p.LogLevel)
	if err != nil {
		return err
	}
	p.LogLevel = level
	p.GitHubToken = strings.TrimSpace(p.GitHubToken)
	p.Repository = strings.TrimSpace(p.Repository)
	if p.Repository != "" {
		if _, err := engine.GitHubSource(p.Repository); err != nil {
			return fmt.Errorf("GitHub 仓库无效，请填写仓库名、所有者/仓库名或 GitHub HTTPS 链接")
		}
	}
	return nil
}

// SavePreferences 将整份个人偏好写入用户配置目录，空值也会覆盖发行配置。
func SavePreferences(p Preferences) error {
	if err := p.normalize(); err != nil {
		return err
	}
	path, err := PreferencesPath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	// 临时文件与目标同目录，创建时即为 0600，写入失败时保留旧文件。
	f, err := os.CreateTemp(dir, ".settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(p); err != nil {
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
