package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// SourceLoad 汇总已加载的工具。单个来源不可用时，其他来源的规则仍然可用。
type SourceLoad struct {
	Rules  []Rule
	Loaded int
	Issues []error
}

func LoadSources(ctx context.Context, sources []string, token string) SourceLoad {
	var result SourceLoad
	seen := make(map[string]bool)
	for index, source := range sources {
		if ctx.Err() != nil {
			break
		}
		rules, err := LoadSourceWithToken(ctx, source, token)
		if err != nil {
			result.Issues = append(result.Issues, fmt.Errorf("来源 %d: %s", index+1, DiagnosticText(err)))
			continue
		}
		result.Loaded++
		for _, rule := range rules {
			if !rule.SupportsCurrentPlatform() {
				continue
			}
			if seen[rule.ID] {
				result.Issues = append(result.Issues, fmt.Errorf("多个来源包含工具 %q，已采用首个定义", rule.ID))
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
	return remote
}
