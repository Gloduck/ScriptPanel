// Package settings 读取 CLI 与 GUI 共用的 JSON 配置。
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"scriptpanel/internal/engine"
)

type Config struct {
	Preferences
	Lang string `json:"lang"`
}

func DefaultPath() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(executable), "scriptpanel.json"), nil
}

func Load() (Config, error) {
	return LoadFrom("")
}

// LoadFrom 默认在程序配置上叠加个人偏好。指定路径时仅读取该文件。
func LoadFrom(path string) (Config, error) {
	if path != "" {
		path, err := filepath.Abs(path)
		if err != nil {
			return Config{}, err
		}
		return loadFiles(false, path)
	}
	sidecar, err := DefaultPath()
	if err != nil {
		return Config{}, err
	}
	prefs, err := PreferencesPath()
	if err != nil {
		// 无个人配置目录的服务账户仍可使用发行配置或命令行指定的规则。
		return loadFiles(true, sidecar)
	}
	return loadFiles(true, sidecar, prefs)
}

func loadFiles(optional bool, paths ...string) (Config, error) {
	var cfg Config
	for _, path := range paths {
		fields, err := readConfigFile(path)
		if optional && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return Config{}, err
		}
		applyConfigFields(&cfg, fields)
	}
	if err := cfg.Preferences.normalize(); err != nil {
		return Config{}, err
	}
	if cfg.Lang == "" {
		cfg.Lang = os.Getenv("LANG")
	}
	if cfg.Lang == "" {
		cfg.Lang = "zh"
	}
	return cfg, nil
}

// 指针字段区分缺省与显式清空，个人配置可用空字符串清除发行配置中的字段。
type configFields struct {
	Lang          *string `json:"lang"`
	LogLevel      *string `json:"logLevel"`
	RuleDirectory *string `json:"ruleDirectory"`
	GitHubToken   *string `json:"githubToken"`
	Repository    *string `json:"repository"`
}

func readConfigFile(path string) (*configFields, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var fields *configFields
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if fields == nil {
		return nil, fmt.Errorf("%s: 配置需要 JSON 对象", path)
	}
	// 每个本地规则目录以声明它的文件为基准解析。
	if dir := fields.RuleDirectory; dir != nil && *dir != "" && !filepath.IsAbs(*dir) {
		*dir = filepath.Join(filepath.Dir(path), *dir)
	}
	return fields, nil
}

func applyConfigFields(cfg *Config, fields *configFields) {
	if fields.Lang != nil {
		cfg.Lang = *fields.Lang
	}
	if fields.LogLevel != nil {
		cfg.LogLevel = *fields.LogLevel
	}
	if fields.RuleDirectory != nil {
		cfg.RuleDirectory = *fields.RuleDirectory
	}
	if fields.GitHubToken != nil {
		cfg.GitHubToken = *fields.GitHubToken
	}
	if fields.Repository != nil {
		cfg.Repository = *fields.Repository
	}
}

// Sources 返回当前配置指定的本地和远程规则来源，顺序与首页按钮一致。
func (cfg Config) Sources() []string {
	var sources []string
	if cfg.RuleDirectory != "" {
		sources = append(sources, cfg.RuleDirectory)
	}
	if cfg.Repository != "" {
		// 加载及保存配置时已校验仓库。转为 URL，避免与同名本地目录混淆。
		if source, err := engine.GitHubSource(cfg.Repository); err == nil {
			sources = append(sources, source)
		}
	}
	return sources
}

func PrivilegeLabel(lang string) string {
	elevated, err := IsProcessElevated()
	zh := strings.HasPrefix(strings.ToLower(lang), "zh")
	if err != nil {
		if zh {
			return "当前权限：未知"
		}
		return "Privilege: unknown"
	}
	if elevated {
		if zh {
			return "当前权限：管理员"
		}
		return "Privilege: administrator"
	}
	if zh {
		return "当前权限：普通用户"
	}
	return "Privilege: standard user"
}
