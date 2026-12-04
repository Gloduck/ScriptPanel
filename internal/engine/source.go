package engine

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"scriptpanel/internal/i18n"
)

// SourceLoad 汇总已加载的工具。单个来源不可用时，其他来源的规则仍然可用。
type SourceLoad struct {
	Rules  []Rule
	Loaded int
	Issues []error
}

// 保留原始错误链供交互界面分类，对外显示的内容仍是脱敏的诊断摘要。
type sourceIssue struct {
	index int
	err   error
}

func (e *sourceIssue) Error() string {
	return e.LocalizedText("zh")
}
func (e *sourceIssue) LocalizedText(locale string) string {
	return fmt.Sprintf(i18n.Text(locale, "sources.loadError"), e.index, DiagnosticTextForLocale(e.err, locale))
}
func (e *sourceIssue) DiagnosticText() string { return e.Error() }
func (e *sourceIssue) Unwrap() error          { return e.err }

func LoadSources(ctx context.Context, sources []string, token string) SourceLoad {
	return (GitHubAccess{Token: token}).LoadSources(ctx, sources)
}

func (access GitHubAccess) LoadSources(ctx context.Context, sources []string) SourceLoad {
	var result SourceLoad
	seen := make(map[string]bool)
	for index, source := range sources {
		if ctx.Err() != nil {
			break
		}
		rules, err := access.LoadSource(ctx, source)
		if err != nil {
			result.Issues = append(result.Issues, &sourceIssue{index + 1, err})
			continue
		}
		result.Loaded++
		for _, rule := range rules {
			if !rule.SupportsCurrentPlatform() {
				continue
			}
			if seen[rule.ID] {
				result.Issues = append(result.Issues, &diagnosticError{key: "sources.duplicateRule", args: []any{rule.ID}})
				continue
			}
			seen[rule.ID] = true
			result.Rules = append(result.Rules, rule)
		}
	}
	return result
}

var repositoryName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
var ownerName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func githubShorthand(source string) (string, bool) {
	name, _, _ := strings.Cut(source, "?")
	owner, repo, hasOwner := strings.Cut(name, "/")
	if hasOwner {
		if !ownerName.MatchString(owner) {
			return "", false
		}
	} else {
		repo = owner
	}
	if !repositoryName.MatchString(repo) || repo == "." || repo == ".." || repo == ".git" {
		return "", false
	}
	return "https://github.com/" + source, true
}

// GitHubSource 用于明确选择 GitHub 的输入框，同名本地文件不会影响解析。
func GitHubSource(input string) (string, error) {
	source := strings.TrimSpace(input)
	if !strings.Contains(source, "://") {
		url, ok := githubShorthand(source)
		if !ok {
			return "", fmt.Errorf("请输入仓库名、所有者/仓库名或 GitHub HTTPS 链接")
		}
		source = url
	}
	if _, err := parseRepoURL(source); err != nil {
		return "", err
	}
	return source, nil
}

// ResolveSource 为启动参数解析来源，优先使用当前工作目录中已存在的本地路径。
func ResolveSource(source string) string {
	if source == "" || strings.Contains(source, "://") {
		return source
	}
	remote, ok := githubShorthand(source)
	if !ok {
		return source
	}
	// Windows 路径不允许问号，带 ref/path 的仓库简写无需探测本地文件。
	if runtime.GOOS == "windows" && strings.Contains(source, "?") {
		return remote
	}
	if _, err := os.Lstat(source); !errors.Is(err, os.ErrNotExist) {
		if abs, err := filepath.Abs(source); err == nil {
			return abs
		}
		return source
	}
	// 缺失的单个 YAML 文件名不当作 GitHub 仓库简写。
	if !strings.ContainsAny(source, "/?") && yamlName(source) {
		return source
	}
	return remote
}

func yamlName(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".yaml" || ext == ".yml"
}

// IsSingleRuleSource 判断显式单窗口参数是否指向一个 YAML 文件，不枚举目录。
func IsSingleRuleSource(source string) bool {
	_, ok := ResolveSingleRuleSource(source)
	return ok
}

// ResolveSingleRuleSource 为显式单文件模式固定目标，避免将以 .yaml 命名的远程目录作为规则加载。
func ResolveSingleRuleSource(source string) (string, bool) {
	source = ResolveSource(source)
	if strings.Contains(source, "://") {
		r, err := parseRepoURL(source)
		if err != nil || r.kind == "tree" {
			return "", false
		}
		if r.kind == "blob" && len(r.refAndPath) > 0 {
			return source, yamlName(r.refAndPath[len(r.refAndPath)-1])
		}
		if !yamlName(r.subpath) {
			return "", false
		}
		u, _ := url.Parse(source) // parseRepoURL 已验证此 URL。
		q := u.Query()
		q.Set("type", "blob")
		u.RawQuery = q.Encode()
		return u.String(), true
	}
	if !yamlName(source) {
		return "", false
	}
	info, err := os.Stat(source)
	if err != nil && !errors.Is(err, os.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
		return "", false
	}
	abs, err := filepath.Abs(source)
	return abs, err == nil
}
