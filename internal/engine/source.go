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
	return e.LocalizedText("en")
}
func (e *sourceIssue) LocalizedText(locale string) string {
	return fmt.Sprintf(i18n.Text(locale, "sources.loadError"), e.index, DiagnosticTextForLocale(e.err, locale))
}
func (e *sourceIssue) DiagnosticText() string { return e.LocalizedText("en") }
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

// 非仓库简写返回空串。仅在简写中解释 @，URL 与其查询参数沿用原有语义。
func githubShorthand(source string) (string, error) {
	target, query, _ := strings.Cut(source, "?")
	name, ref, hasRef := strings.Cut(target, "@")
	owner, repo, hasOwner := strings.Cut(name, "/")
	if hasOwner {
		if !ownerName.MatchString(owner) {
			return "", nil
		}
	} else {
		repo = owner
	}
	if !repositoryName.MatchString(repo) || repo == "." || repo == ".." || repo == ".git" {
		return "", nil
	}
	if !hasRef {
		return "https://github.com/" + source, nil
	}
	params, err := url.ParseQuery(query)
	if err != nil || params.Has("ref") || !validShorthandRef(ref) {
		return "", errors.New("repository shorthand requires a valid branch or tag specified with either @name or ?ref=name")
	}
	params.Set("ref", ref)
	return "https://github.com/" + name + "?" + params.Encode(), nil
}

func validShorthandRef(ref string) bool {
	if ref == "" || strings.HasSuffix(ref, ".") || strings.Contains(ref, "..") || strings.Contains(ref, "@{") ||
		strings.ContainsAny(ref, "~^:?*[\\") || strings.IndexFunc(ref, func(r rune) bool { return r <= ' ' || r == 0x7f }) >= 0 {
		return false
	}
	for _, part := range strings.Split(ref, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

// GitHubSource 用于明确选择 GitHub 的输入框，同名本地文件不会影响解析。
func GitHubSource(input string) (string, error) {
	source := strings.TrimSpace(input)
	if !strings.Contains(source, "://") {
		remote, err := githubShorthand(source)
		if err != nil {
			return "", err
		}
		if remote == "" {
			return "", errors.New("expected a repository name, owner/repo or GitHub HTTPS URL; repository names may include @branch or @tag")
		}
		source = remote
	}
	if _, err := parseRepoURL(source); err != nil {
		return "", err
	}
	return source, nil
}

// ResolveSource 为启动参数解析来源，优先使用当前工作目录中已存在的本地路径。
func ResolveSource(source string) string {
	resolved, _ := resolveSource(source)
	return resolved
}

func resolveSource(source string) (string, error) {
	if source == "" || strings.Contains(source, "://") {
		return source, nil
	}
	remote, parseErr := githubShorthand(source)
	if remote == "" && parseErr == nil {
		return source, nil
	}
	// 查询串及部分合法 Git 引用包含 Windows 文件名不允许的字符。
	if runtime.GOOS != "windows" || !strings.ContainsAny(source, `?<>|"`) {
		if _, err := os.Lstat(source); !errors.Is(err, os.ErrNotExist) {
			if abs, err := filepath.Abs(source); err == nil {
				return abs, nil
			}
			return source, nil
		}
	}
	if parseErr != nil {
		return source, parseErr
	}
	// 缺失的单个 YAML 文件名不当作 GitHub 仓库简写。
	if !strings.ContainsAny(source, "/?@") && yamlName(source) {
		return source, nil
	}
	return remote, nil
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
	source, err := resolveSource(source)
	if err != nil {
		return "", false
	}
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
