// Package settings 读取 CLI 与 GUI 共用的 JSON 配置。
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"scriptpanel/internal/engine"
	"scriptpanel/internal/i18n"
)

type WebConfig struct {
	Listen   string `json:"listen"`
	Username string `json:"username"`
	Password string `json:"password"`
}

func (w WebConfig) Defaults() WebConfig {
	if strings.TrimSpace(w.Listen) == "" {
		w.Listen = "127.0.0.1:8080"
	}
	if w.Username == "" {
		w.Username = "admin"
	}
	return w
}

type Config struct {
	Preferences
	Web      WebConfig `json:"web"`
	Lang     string    `json:"lang"`
	UILocale string    `json:"-"`
	sidecar  string
	source   string
	explicit bool
}

const configName = "scriptpanel.json"

func sidecarPath(executable, platform string) string {
	dir := filepath.Dir(executable)
	if platform == "darwin" && filepath.Base(dir) == "MacOS" {
		contents := filepath.Dir(dir)
		bundle := filepath.Dir(contents)
		if filepath.Base(contents) == "Contents" && strings.EqualFold(filepath.Ext(bundle), ".app") {
			dir = filepath.Dir(bundle)
		}
	}
	return filepath.Join(dir, configName)
}

func DefaultPath() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	return sidecarPath(executable, runtime.GOOS), nil
}

func Load() (Config, error) {
	executable, err := os.Executable()
	if err != nil {
		return Config{}, err
	}
	return LoadForExecutable(executable)
}

// LoadForExecutable 按软件位置选择配置，并记录 GUI 的保存位置。
func LoadForExecutable(executable string) (Config, error) {
	absolute, err := filepath.Abs(executable)
	if err != nil {
		return Config{}, err
	}
	path := sidecarPath(absolute, runtime.GOOS)
	file, err := selectConfig(path)
	if err != nil {
		return Config{sidecar: path}, err
	}
	return file.effective(path)
}

// LoadFrom 在显式指定路径时只读取该文件。
func LoadFrom(path string) (Config, error) {
	if path == "" {
		return Load()
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return Config{}, err
	}
	file, err := readConfigFile(absolute)
	if err != nil {
		return Config{}, err
	}
	cfg, err := file.effective(absolute)
	cfg.explicit = true
	return cfg, err
}

type configFile struct {
	path   string
	data   []byte
	values Config
}

func selectConfig(sidecar string) (configFile, error) {
	file, err := readConfigFile(sidecar)
	if !configMissing(err) {
		return file, err
	}
	userPath, err := PreferencesPath()
	if err == nil {
		file, err = readConfigFile(userPath)
		if !configMissing(err) {
			return file, err
		}
	}
	// 无个人配置目录的服务账户也可以使用内置默认值。
	return configFile{}, nil
}

func configMissing(err error) bool {
	// Windows 还把网络不可达归入 os.ErrNotExist。只接受文件或父路径确实缺失。
	return errors.Is(err, syscall.ENOENT) || (runtime.GOOS == "windows" && errors.Is(err, syscall.ENOTDIR))
}

func readConfigFile(path string) (configFile, error) {
	data, err := os.ReadFile(path)
	if configMissing(err) {
		// 悬空符号链接是已存在但无法读取的配置，不能跳过。
		if _, statErr := os.Lstat(path); statErr == nil {
			return configFile{}, fmt.Errorf("%s: configuration symlink target does not exist", path)
		} else if !configMissing(statErr) {
			return configFile{}, statErr
		}
	}
	if err != nil {
		return configFile{}, err
	}
	return parseConfigFile(path, data)
}

func parseConfigFile(path string, data []byte) (configFile, error) {
	var values *struct {
		Config
		UILanguage *string `json:"uiLanguage"`
	}
	if err := json.Unmarshal(data, &values); err != nil {
		return configFile{}, fmt.Errorf("%s: %w", path, err)
	}
	if values == nil {
		return configFile{}, fmt.Errorf("%s: configuration must be a JSON object", path)
	}
	cfg := values.Config
	if values.UILanguage != nil {
		cfg.UILanguage = *values.UILanguage
	} else if cfg.Lang != "" {
		// 旧配置的 lang 曾控制两个界面。显式空 uiLanguage 则始终跟随系统。
		cfg.UILanguage = i18n.Resolve(cfg.Lang)
	}
	return configFile{path: path, data: data, values: cfg}, nil
}

func (file configFile) effective(sidecar string) (Config, error) {
	cfg := file.values
	cfg.sidecar = sidecar
	cfg.source = file.path
	cfg.Web = cfg.Web.Defaults()
	if dir := cfg.RuleDirectory; dir != "" && !filepath.IsAbs(dir) {
		cfg.RuleDirectory = filepath.Join(filepath.Dir(file.path), dir)
	}
	if err := cfg.Preferences.normalize(); err != nil {
		return Config{sidecar: sidecar}, fmt.Errorf("%s: %w", file.path, err)
	}
	if cfg.Lang == "" {
		cfg.Lang = os.Getenv("LANG")
	}
	if cfg.Lang == "" {
		cfg.Lang = "zh"
	}
	cfg.UILocale = i18n.Resolve(cfg.UILanguage)
	return cfg, nil
}

// SourcePath 返回实际加载配置的位置；使用内置默认值时返回便携配置的保存位置。
func (cfg Config) SourcePath() string {
	if cfg.source != "" {
		return cfg.source
	}
	return cfg.sidecar
}

// Sources 返回当前配置指定的本地和远程规则来源，顺序与首页按钮一致。
func (cfg Config) Sources() []string {
	var sources []string
	if cfg.RuleDirectory != "" {
		sources = append(sources, cfg.RuleDirectory)
	}
	if cfg.GitHubRepository != "" {
		// 加载及保存配置时已校验仓库。转为 URL，避免与同名本地目录混淆。
		if source, err := engine.GitHubSource(cfg.GitHubRepository); err == nil {
			sources = append(sources, source)
		}
	}
	return sources
}

func PrivilegeLabel(lang string) string {
	elevated, err := IsProcessElevated()
	if err != nil {
		return i18n.Text(lang, "privilege.unknown")
	}
	if elevated {
		return i18n.Text(lang, "privilege.admin")
	}
	return i18n.Text(lang, "privilege.standard")
}
