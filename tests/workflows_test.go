package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

var cli string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "scriptpanel-cli-test-*")
	if err != nil {
		panic(err)
	}
	cli = filepath.Join(dir, "scriptpanel")
	if runtime.GOOS == "windows" {
		cli += ".exe"
	}
	build := exec.Command("go", "build", "-buildvcs=false", "-o", cli, "../cmd/scriptpanel")
	build.Stdout = os.Stdout
	build.Stderr = os.Stderr
	if err = build.Run(); err != nil {
		_ = os.RemoveAll(dir)
		os.Exit(1)
	}
	// 测试启动的 CLI 只读取临时用户目录里的设置。
	for _, key := range []string{"XDG_CONFIG_HOME", "HOME", "AppData"} {
		if err := os.Setenv(key, dir); err != nil {
			panic(err)
		}
	}
	result := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(result)
}

type fixture struct {
	t   *testing.T
	dir string
}

func setup(t *testing.T) fixture { return fixture{t, t.TempDir()} }
func (f fixture) write(name, content string) string {
	f.t.Helper()
	path := filepath.Join(f.dir, name)
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		f.t.Fatal(err)
	}
	return path
}
func (f fixture) rule(steps string) string {
	return f.write("rule.yaml", "id: test\ntitle: 验收\nfunctions:\n  - id: run\n    title: 运行\n    steps:\n"+steps+"\n")
}
func (f fixture) call(rule, tool, function string, expectOK bool, env []string, extra ...string) string {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args := append([]string{"run", "--rules", rule, "--tool", tool, "--function", function, "--lang", "zh"}, extra...)
	cmd := exec.CommandContext(ctx, cli, args...)
	cmd.Dir = f.dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		f.t.Fatalf("%s: %v\n%s", function, ctx.Err(), out)
	}
	if (err == nil) != expectOK {
		f.t.Fatalf("%s: %v\n%s", function, err, out)
	}
	return string(out)
}
func (f fixture) run(steps string, success bool) string {
	f.t.Helper()
	return f.call(f.rule(steps), "test", "run", success, nil)
}
func (f fixture) assertFile(name, want string) {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.dir, name))
	if err != nil || string(data) != want {
		f.t.Fatalf("%s = %q, %v; want %q", name, data, err, want)
	}
}
func TestExternalRules(t *testing.T) {
	dir, enabled := os.LookupEnv("SCRIPTPANEL_TEST_RULES_DIR")
	if !enabled {
		t.Skip("设置 SCRIPTPANEL_TEST_RULES_DIR 后运行外部规则验收")
	}
	if dir == "" {
		t.Fatal("SCRIPTPANEL_TEST_RULES_DIR 已设置但目录为空")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	ruleFile := func(t *testing.T, group string) string {
		t.Helper()
		path := filepath.Join(dir, group, "rule.yaml")
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if !info.Mode().IsRegular() {
			t.Fatalf("外部规则需要普通文件：%s", path)
		}
		return path
	}
	t.Run("Java", func(t *testing.T) {
		rule := ruleFile(t, "java")
		t.Run("EmptyPath", func(t *testing.T) {
			checkRuleOnEmptyPath(t, rule, "java-env", "current", "当前 PATH 中找不到 java")
		})
		t.Run("Switch", func(t *testing.T) { checkJavaSwitch(t, rule) })
		t.Run("UninstallRejectsParent", func(t *testing.T) { checkJavaUninstallRejectsParent(t, rule) })
	})
	t.Run("Paseo", func(t *testing.T) {
		rule := ruleFile(t, "paseo")
		t.Run("EmptyPath", func(t *testing.T) {
			checkRuleOnEmptyPath(t, rule, "paseo", "statusPaseo", "未找到 Paseo CLI")
		})
		t.Run("ScopedPackage", func(t *testing.T) { checkPaseoScopedPackage(t, rule) })
	})
}

func checkRuleOnEmptyPath(t *testing.T, rule, tool, function, message string) {
	t.Helper()
	f := setup(t)
	log := f.call(rule, tool, function, true, []string{"PATH=" + f.dir})
	if !strings.Contains(log, message) {
		t.Errorf("%s", log)
	}
}

func checkPaseoScopedPackage(t *testing.T, rule string) {
	if runtime.GOOS == "windows" {
		t.Skip("使用 POSIX shell 模拟 npm")
	}
	f := setup(t)
	if err := os.Symlink("/bin/sh", filepath.Join(f.dir, "sh")); err != nil {
		t.Fatal(err)
	}
	npm := f.write("npm", `#!/bin/sh
[ "$*" = 'ls --global --depth=0 --json' ] || exit 42
echo '{"dependencies":{"@opencode/cli":{"version":"2"}}}'
`)
	if err := os.Chmod(npm, 0755); err != nil {
		t.Fatal(err)
	}
	log := f.call(rule, "paseo", "installOpenCode", true, []string{"PATH=" + f.dir})
	if !strings.Contains(log, "已安装 OpenCode") {
		t.Fatal(log)
	}
}

func TestLazyExpressionAndBytes(t *testing.T) {
	f := setup(t)
	log := f.run(`      - {id: skipped, when: false, value: {expr: 'parseJson("invalid")'}}
      - {id: text, value: {expr: 'if(true, "中文🌱", parseJson("invalid"))'}}
      - {id: bytes, value: {expr: 'encodeText(steps.text, "UTF-8")'}}
      - {id: save, use: createFile, params: {path: text.bin, content: {expr: 'steps.bytes'}}}
      - {id: read, use: readFile, params: {path: {expr: 'steps.save.path'}}}
      - {id: out, value: {expr: 'decodeText(steps.read.content, "UTF-8")'}}
      - {id: done, finish: {result: success, message: {expr: 'if(stringLength(steps.out) == 3, steps.out, "wrong")'}}}`, true)
	if !strings.Contains(log, "中文🌱") {
		t.Fatal(log)
	}
	f.assertFile("text.bin", "中文🌱")
}

func TestRollbackByStatusAndReverseOrder(t *testing.T) {
	f := setup(t)
	f.write("existing", "keep")
	f.run(`      - {id: first, value: 1}
      - {id: undoFirst, rollbackFor: first, use: updateFile, params: {path: trace, content: first}}
      - {id: second, value: 2}
      - {id: undoSecond, rollbackFor: second, use: updateFile, params: {path: trace, content: second}}
      - {id: fail, use: createFile, params: {path: existing, content: replace}}
      - {id: undoFailed, rollbackFor: fail, rollbackForStatus: [failed, cancelled], use: createFile, params: {path: trace, content: failed}}
      - {id: wrongStatus, rollbackFor: fail, rollbackForStatus: success, use: deleteFile, params: {path: existing}}`, false)
	f.assertFile("trace", "first")
	f.assertFile("existing", "keep")
}

func TestCLIRunCommandNonzeroExit(t *testing.T) {
	// 运行可预测的子命令，让 YAML 读取两个输出流和退出码。
	command := `{command: /bin/sh, args: ["-c", "printf private-out; printf private-err >&2; exit 7"]}`
	if runtime.GOOS == "windows" {
		command = `{command: cmd.exe, args: ["/d", "/c", "echo private-out& echo private-err 1>&2& exit /b 7"]}`
	}
	for _, tc := range []struct {
		name     string
		failWhen string
		success  bool
		message  string
	}{
		{"continue", "false", true, "规则选择继续"},
		{"fail", "steps.child.exitCode == 7", false, "规则选择失败：private-err"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			rule := f.rule(fmt.Sprintf(`      - {id: child, use: runCommand, params: %s}
      - {id: undo, rollbackFor: child, use: createFile, params: {path: rolled-back, content: restored}}
      - id: check
        when: {expr: 'steps.child.exitCode == 7 && contains(steps.child.stdout, "private-out") && contains(steps.child.stderr, "private-err")'}
        use: createFile
        params: {path: continued, content: yes}
      - {id: reject, when: {expr: '%s'}, finish: {result: failed, message: {expr: 'concat("规则选择失败：", steps.child.stderr)'}}}
      - {id: done, finish: {result: success, message: 规则选择继续}}`, command, tc.failWhen))
			log := f.call(rule, "test", "run", tc.success, nil, "--log-level", "debug")
			f.assertFile("continued", "yes")
			if !strings.Contains(log, tc.message) || strings.Contains(log, "private-out") ||
				(tc.success && strings.Contains(log, "private-err")) {
				t.Fatal(log)
			}
			if tc.success {
				if _, err := os.Stat(filepath.Join(f.dir, "rolled-back")); !os.IsNotExist(err) {
					t.Fatalf("正常结束不应触发回滚：%v", err)
				}
			} else {
				f.assertFile("rolled-back", "restored")
			}
		})
	}
}

func TestBadRollbackReferenceRejectedBeforeExecution(t *testing.T) {
	f := setup(t)
	f.run(`      - {id: start, use: createFile, params: {path: mark, content: created}}
      - {id: undo, rollbackFor: typo, use: deleteFile, params: {path: mark}}`, false)
	if _, err := os.Stat(filepath.Join(f.dir, "mark")); !os.IsNotExist(err) {
		t.Fatal("规则校验前执行了步骤")
	}
}

func TestSubmitDynamicChoicesAndFalsyDefaults(t *testing.T) {
	f := setup(t)
	p := f.rule(`      - {id: data, value: [{name: 本机版本, id: 42}]}
      - id: form
        fields:
          - {key: build, type: select, required: true, options: {from: {expr: 'steps.data'}, labelKey: name, valueKey: id}}
          - {key: activate, type: bool, value: false, default: true}
          - {key: limit, type: number, value: 0, default: 500}
          - {key: files, type: file, multiple: true, value: [], default: [missing.zip]}
      - {id: valid, when: {expr: 'steps.form.build == 42 && !steps.form.activate && steps.form.limit == 0 && listLength(steps.form.files) == 0'}, finish: {result: success, message: 验证通过}}
      - {id: invalid, finish: {result: failed, message: 错误初值}}`)
	ans := f.write("answers.json", `{"form":{"build":42}}`)
	log := f.call(p, "test", "run", true, nil, "--answers", ans)
	if !strings.Contains(log, "验证通过") {
		t.Fatal(log)
	}
	f.write("answers.json", `{"form":{"build":"本机版本"}}`)
	f.call(p, "test", "run", false, nil, "--answers", ans)
}

func TestConditionalOptionsFilterSingleAndMultipleAnswers(t *testing.T) {
	f := setup(t)
	rule := f.rule(`      - {id: allowed, value: false}
      - id: form
        fields:
          - key: one
            type: select
            options: &choices
              - {label: First, value: first}
              - {label: {expr: 'concat(steps.absent, " hidden")'}, value: hidden, when: {expr: 'steps.allowed'}}
              - {label: Last, value: last, when: true}
          - {key: many, type: multiSelect, options: *choices}
      - {id: done, finish: {result: success, message: 已提交}}`)
	for _, tc := range []struct {
		answers string
		ok      bool
	}{
		{`{"form":{"one":"last","many":["first","last"]}}`, true},
		{`{"form":{"one":"hidden","many":["first"]}}`, false},
		{`{"form":{"one":"first","many":["last","hidden"]}}`, false},
	} {
		f.call(rule, "test", "run", tc.ok, nil, "--answers", f.write("choice-answers.json", tc.answers))
	}
}

func TestCLITemplateFormAnswerKeys(t *testing.T) {
	f := setup(t)
	const rule = `id: test
templates:
  prompt:
    steps:
      - id: path
        fields: &fields [{key: s, type: input, required: true}]
    outputs: {s: {expr: 'steps.path.s'}}
functions:
  - id: run
    steps:
      - {id: started, use: createFile, params: {path: started, content: running}}
      - {id: standalone.path, fields: *fields}
      - {id: first, call: prompt}
      - {id: second, call: prompt}
      - id: done
        finish: {result: success, message: {expr: 'concat(steps["standalone.path"].s, concat(steps.first.s, steps.second.s))'}}
`
	answers := f.write("answers.json", `{"standalone.path":{"s":"A"},"first.path":{"s":"B"},"second.path":{"s":"C"}}`)
	out := f.call(f.write("valid.yaml", rule), "test", "run", true, nil, "--answers", answers, "--log-level", "off")
	if strings.TrimSpace(out) != "ABC" {
		t.Fatalf("模板调用未分别取得答案：%s", out)
	}
	invalid := strings.NewReplacer("standalone.path", "first.path", "path: started", "path: should-not-run").Replace(rule)
	out = f.call(f.write("ambiguous.yaml", invalid), "test", "run", false, nil, "--answers", answers)
	if !strings.Contains(out, "first.path") {
		t.Fatal(out)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "should-not-run")); !os.IsNotExist(err) {
		t.Fatalf("表单地址发生冲突时仍执行了前序步骤：%v", err)
	}
}

func TestArchiveRewritesAndStripsRoot(t *testing.T) {
	for _, suffix := range []string{"zip", "tar", "tar.gz", "tgz"} {
		t.Run(suffix, func(t *testing.T) {
			f := setup(t)
			if err := os.Mkdir(filepath.Join(f.dir, "source"), 0755); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"edit", "keep", "remove"} {
				f.write(filepath.Join("source", name), name)
			}
			f.write("modified", "new")
			log := f.run(fmt.Sprintf(`      - {id: pack, use: createArchive, params: {path: archive.%s, entries: [{source: source, name: root}]}}
      - {id: edit, use: writeArchiveEntries, params: {path: {expr: 'steps.pack.path'}, overwrite: true, entries: [{source: modified, name: root/edit}]}}
      - {id: remove, use: removeArchiveEntries, params: {path: {expr: 'steps.pack.path'}, names: [root/remove, root/missing]}}
      - {id: extract, use: extractArchive, params: {path: {expr: 'steps.pack.path'}, destination: unpacked, stripRoot: true}}
      - {id: done, finish: {result: success, message: {expr: 'steps.remove.removed[0]'}}}`, suffix), true)
			if !strings.Contains(log, "root/remove") {
				t.Fatal(log)
			}
			f.assertFile("unpacked/edit", "new")
			f.assertFile("unpacked/keep", "keep")
			if _, err := os.Stat(filepath.Join(f.dir, "unpacked", "remove")); !os.IsNotExist(err) {
				t.Fatal(err)
			}
		})
	}
}

func TestExtractArchiveEmptyDestinationRollback(t *testing.T) {
	f := setup(t)
	f.write("source", "installed")
	dest := filepath.Join(f.dir, "installed")
	if err := os.Mkdir(dest, 0755); err != nil {
		t.Fatal(err)
	}
	root, err := os.Stat(dest)
	if err != nil || !os.SameFile(root, root) {
		t.Fatalf("记录安装根目录身份失败：%v", err)
	}
	f.run(`      - {id: pack, use: createArchive, params: {path: archive.zip, entries: [{source: source, name: bin/tool}, {source: source, name: bin/config}]}}
      - {id: extract, use: extractArchive, params: {path: archive.zip, emptyDestination: installed}}
      - {id: extra, use: createFile, params: {path: installed/bin/extra, content: user}}
      - {id: replace, use: updateFile, params: {path: installed/bin/config, content: changed}}
      - {id: fail, use: readFile, params: {path: missing}}`, false)
	current, err := os.Stat(dest)
	if err != nil || !os.SameFile(root, current) {
		t.Fatalf("安装根目录被替换：%v", err)
	}
	f.assertFile("installed/bin/config", "changed")
	f.assertFile("installed/bin/extra", "user")
	if _, err := os.Lstat(filepath.Join(dest, "bin", "tool")); !os.IsNotExist(err) {
		t.Fatalf("解压的文件未回滚：%v", err)
	}
}

func TestLocalHTTPRedirectErrorBodyAndTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/begin":
			http.Redirect(w, r, "/body", http.StatusFound)
		case "/body":
			w.WriteHeader(http.StatusTeapot)
			_, _ = w.Write([]byte("响应"))
		case "/wait":
			<-r.Context().Done()
		}
	}))
	defer server.Close()
	f := setup(t)
	rule := f.rule(fmt.Sprintf(`      - {id: first, use: httpRequest, params: {method: GET, url: "%[1]s/begin", followRedirects: false}}
      - {id: final, use: httpRequest, params: {method: GET, url: "%[1]s/begin"}}
      - {id: got, value: {expr: 'decodeText(steps.final.body, "utf-8")'}}
      - {id: ok, when: {expr: 'steps.first.statusCode == 302 && steps.final.statusCode == 418'}, finish: {result: success, message: {expr: 'steps.got'}}}
      - {id: bad, finish: {result: failed, message: 状态不符}}`, server.URL))
	cmd := exec.Command(cli, "run", "--rules", rule, "--tool", "test", "--function", "run", "--lang", "zh")
	var diag bytes.Buffer
	cmd.Stderr = &diag
	out, err := cmd.Output()
	if err != nil || string(out) != "响应\n" || !strings.Contains(diag.String(), "HTTP 418") {
		t.Fatalf("exit=%v, stdout=%q, stderr=%q", err, out, diag.String())
	}
	f.run(fmt.Sprintf(`      - {id: slow, use: httpRequest, params: {method: GET, url: "%s/wait", timeout: 80}}`, server.URL), false)
}

func TestTempDirectoryCleanupAndFormCancellation(t *testing.T) {
	f := setup(t)
	f.write("keep", "existing")
	log := f.run(`      - {id: tmp, use: createTempDirectory, params: {parent: "."}}
      - {id: record, use: createFile, params: {path: tmp-name, content: {expr: 'steps.tmp.path'}}}
      - {id: ok, finish: {result: success, message: 完成}}`, true)
	name, err := os.ReadFile(filepath.Join(f.dir, "tmp-name"))
	if err != nil {
		t.Fatal(log, err)
	}
	if _, err = os.Stat(string(name)); !os.IsNotExist(err) {
		t.Fatalf("临时目录未被清除：%s", name)
	}
	f.assertFile("keep", "existing")
	log = f.run(`      - {id: input, fields: [{type: input, key: text, required: true}]}
      - {id: undo, rollbackFor: input, rollbackForStatus: cancelled, use: createFile, params: {path: cancelled, content: yes}}`, false)
	if !bytes.Contains([]byte(log), []byte("cancel")) && !strings.Contains(log, "取消") {
		t.Fatalf("%s", log)
	}
	f.assertFile("cancelled", "yes")
}

func TestCLIRuntimeDiagnosticsGoToStderr(t *testing.T) {
	f := setup(t)
	rule := f.rule(`      - {id: lookup, use: httpRequest, params: {method: "invalid method", url: "https://example.invalid"}}
      - {id: undo, use: readFile, params: {path: missing-rollback-file}, rollbackFor: lookup, rollbackForStatus: failed}`)
	cfg := f.write("ui.json", `{"uiLanguage":"zh"}`)
	cmd := exec.Command(cli, "run", "--config", cfg, "--rules", rule, "--tool", "test", "--function", "run", "--log-level", "debug")
	cmd.Dir = f.dir
	var diag bytes.Buffer
	cmd.Stderr = &diag
	out, err := cmd.Output()
	if err == nil || cmd.ProcessState.ExitCode() != 1 || len(out) != 0 {
		t.Fatalf("exit=%v, stdout=%q, stderr=%q", err, out, diag.String())
	}
	for _, message := range []string{
		"[info] Starting function run", "[debug] Step lookup (running)",
		"[error] Step lookup:", "invalid method",
		"[error] Rollback undo failed:", "missing-rollback-file",
		"[info] Finished function run (failed)",
	} {
		if !strings.Contains(diag.String(), message) {
			t.Errorf("标准错误缺少 %q：%s", message, diag.String())
		}
	}
	if strings.Count(diag.String(), "missing-rollback-file") != 1 {
		t.Fatalf("回滚诊断重复：%s", diag.String())
	}
}

// 把 zsh 的用户配置指向临时目录，验证真实 JDK 切换流程及跨进程持久化。
func checkJavaSwitch(t *testing.T, rule string) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("此用例需要以普通用户身份使用隔离的 POSIX shell 配置")
	}
	f := setup(t)
	bin := filepath.Join(f.dir, "test jdk", "bin")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"java", "javac"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nprintf 'fixture JDK\\n' >&2\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"SHELL=/bin/zsh", "ZDOTDIR=" + f.dir}
	init := f.rule(`      - {id: seed, use: setEnv, params: {scope: user, name: JAVA_HOME, value: /old-fixture-jdk}}`)
	f.call(init, "test", "run", true, env)
	answers, err := json.Marshal(map[string]any{"pick": map[string]any{"home": filepath.Dir(bin)}})
	if err != nil {
		t.Fatal(err)
	}
	log := f.call(rule, "java-env", "switch", true, env, "--answers", f.write("answers.json", string(answers)))
	if !strings.Contains(log, "已设置当前用户的 Java 环境变量：") {
		t.Fatal(log)
	}
	check := f.rule(`      - {id: home, use: getEnv, params: {scope: user, name: JAVA_HOME}}
      - {id: report, use: createFile, params: {path: "saved-home", content: {expr: 'steps.home.value'}}}`)
	f.call(check, "test", "run", true, env)
	f.assertFile("saved-home", filepath.Dir(bin))
}

func checkJavaUninstallRejectsParent(t *testing.T, rule string) {
	if runtime.GOOS == "windows" {
		t.Skip("此用例使用隔离的 POSIX shell 配置")
	}
	f := setup(t)
	root := filepath.Join(f.dir, "installations")
	if err := os.MkdirAll(filepath.Join(root, "jdk", "bin"), 0755); err != nil {
		t.Fatal(err)
	}
	f.write("installations/keep", "unrelated")
	answers, err := json.Marshal(map[string]any{"pick": map[string]string{"root": root}})
	if err != nil {
		t.Fatal(err)
	}
	log := f.call(rule, "java-env", "uninstall", false, []string{"SHELL=/bin/zsh", "ZDOTDIR=" + f.dir},
		"--answers", f.write("answers.json", string(answers)), "--log-level", "debug")
	if !strings.Contains(log, "invalidJdk (failed)") || strings.Contains(log, "deleteAccess (running)") || strings.Contains(log, "remove (running)") {
		t.Fatal(log)
	}
	f.assertFile("installations/keep", "unrelated")
}

func TestCLITextareaContinuation(t *testing.T) {
	f := setup(t)
	rule := f.rule(`      - id: form
        title: 填写巡检信息
        fields:
          - {key: note, title: 备注, type: textarea, default: "第一项\n第二项"}
          - {key: next, title: 下一项, type: input}
      - id: done
        finish:
          result: success
          message: {expr: 'concat(steps.form.note, concat("|", steps.form.next))'}`)
	for _, tc := range []struct {
		name, input, want string
		continuations     int
	}{
		{"default", "\n后续\n", "第一项\n第二项|后续\n", 0},
		{"multiline", "ces\n\n第二行\n.\n后续\n", "ces\n\n第二行|后续\n", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(cli, "run", "--rules", rule, "--tool", "test", "--function", "run", "--lang", "zh")
			cmd.Stdin = strings.NewReader(tc.input)
			var prompts bytes.Buffer
			cmd.Stderr = &prompts
			out, err := cmd.Output()
			if err != nil || string(out) != tc.want {
				t.Fatalf("stdout=%q, stderr=%q, err=%v", out, prompts.String(), err)
			}
			log := prompts.String()
			if strings.Count(log, "填写巡检信息") != 1 || !strings.Contains(log, "[表单] 填写巡检信息 | 提示 首行回车可沿用默认值\n") {
				t.Errorf("表单标题和通用提示应同一行显示一次：%q", log)
			}
			const note = "[1/2] 备注 | 默认值 第一项, 第二项 | 提示 单独输入 . 后回车结束\n"
			wantPrompts := note + strings.Repeat("  > ", 1+tc.continuations) + "\n[2/2] 下一项\n"
			if !strings.Contains(log, wantPrompts) {
				t.Errorf("备注内容、操作提示和输入行排版不符：%q", log)
			}
		})
	}
}

func TestCLIReadsSiblingSettingsAndListsGroupsInOrder(t *testing.T) {
	f := setup(t)
	app := filepath.Join(f.dir, filepath.Base(cli))
	executable, err := os.ReadFile(cli)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(app, executable, 0700); err != nil {
		t.Fatal(err)
	}
	rule := `id: grouped
title: {en: English title, zh: 中文标题}
functions:
  - {id: install, group: Tools, steps: []}
  - {id: current, steps: []}
  - {id: update, group: Tools, steps: []}
  - {id: inspect, group: Diagnostics, steps: []}
`
	f.write("fixture.yaml", rule)
	f.write("scriptpanel.json", `{"ruleDirectory":"fixture.yaml","lang":"zh"}`)
	run := func(args ...string) (string, string) {
		t.Helper()
		cmd := exec.Command(app, args...)
		cmd.Dir = t.TempDir()
		var out, diagnostics bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &diagnostics
		if err := cmd.Run(); err != nil {
			t.Fatalf("%v: %v %s", args, err, diagnostics.String())
		}
		return out.String(), diagnostics.String()
	}
	out, diag := run("list")
	want := "grouped  中文标题\n  Tools\n    install  install\n    update  update\n  默认组\n    current  current\n  Diagnostics\n    inspect  inspect\n"
	if out != want || !strings.Contains(diag, "[info] Privilege:") {
		t.Fatalf("stdout=%q, stderr=%q", out, diag)
	}
	override := f.write("other.yaml", strings.Replace(rule, "id: grouped", "id: other", 1))
	out, diag = run("list", "--rules", override, "--lang", "en")
	if !strings.HasPrefix(out, "other  English title\n") || !strings.Contains(diag, "Privilege:") {
		t.Fatalf("stdout=%q, stderr=%q", out, diag)
	}
}

func TestCLIDefaultConfigSelection(t *testing.T) {
	f := setup(t)
	app := filepath.Join(f.dir, filepath.Base(cli))
	executable, err := os.ReadFile(cli)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(app, executable, 0700); err != nil {
		t.Fatal(err)
	}
	userRoot := t.TempDir()
	for _, key := range []string{"XDG_CONFIG_HOME", "HOME", "AppData"} {
		t.Setenv(key, userRoot)
	}
	configRoot, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(configRoot+string(filepath.Separator), userRoot+string(filepath.Separator)) {
		t.Fatalf("用户配置目录未隔离：%q", configRoot)
	}
	userDir := filepath.Join(configRoot, "ScriptPanel")
	if err := os.MkdirAll(userDir, 0700); err != nil {
		t.Fatal(err)
	}
	user := fixture{t: t, dir: userDir}
	user.write("settings.json", "{")
	user.write("user.yaml", "id: user\nfunctions: []\n")
	userFile := user.write("scriptpanel.json", `{"ruleDirectory":"user.yaml","lang":"en"}`)
	sidecar := f.write("scriptpanel.json", "{}")
	f.write("explicit.yaml", "id: explicit\nfunctions: []\n")
	explicit := f.write("explicit.json", `{"ruleDirectory":"explicit.yaml","lang":"en"}`)
	cwd := t.TempDir()
	run := func(ok bool, args ...string) (string, string) {
		t.Helper()
		cmd := exec.Command(app, append([]string{"list"}, args...)...)
		cmd.Dir = cwd
		var diag bytes.Buffer
		cmd.Stderr = &diag
		out, err := cmd.Output()
		if (err == nil) != ok {
			t.Fatalf("%v: %v，stdout=%q，stderr=%q", args, err, out, diag.String())
		}
		return string(out), diag.String()
	}
	if out, _ := run(true); out != "" {
		t.Fatalf("软件旁的空配置不应合并用户规则：%q", out)
	}
	f.write("scriptpanel.json", "{")
	if _, diag := run(false); !strings.Contains(diag, sidecar) {
		t.Fatalf("损坏的软件配置未返回其路径：%q", diag)
	}
	if out, _ := run(true, "--config", explicit); !strings.HasPrefix(out, "explicit  ") {
		t.Fatalf("显式配置未隔离损坏的软件配置：%q", out)
	}
	if err := os.Remove(sidecar); err != nil {
		t.Fatal(err)
	}
	if out, _ := run(true); !strings.HasPrefix(out, "user  ") {
		t.Fatalf("缺少软件配置时未读取用户配置：%q", out)
	}
	if err := os.Remove(userFile); err != nil {
		t.Fatal(err)
	}
	if out, _ := run(true); out != "" {
		t.Fatalf("缺少新配置时不应读取旧文件：%q", out)
	}
}

func TestCLIConfigFromAnotherDirectory(t *testing.T) {
	configDir := setup(t)
	work := setup(t)
	config := configDir.write("custom config.json", `{"ruleDirectory":"./rule.yaml","lang":"zh"}`)
	configDir.rule(`      - id: pick
        fields: [{key: name, type: input}]
      - {id: save, use: createFile, params: {path: marker, content: {expr: 'steps.pick.name'}}}
      - {id: done, finish: {result: success, message: {expr: 'steps.pick.name'}}}`)
	work.write("rule.yaml", "id: local\nfunctions: []")
	work.write("answers.json", `{"pick":{"name":"来自工作目录"}}`)
	relative, err := filepath.Rel(work.dir, config)
	if err != nil {
		t.Fatal(err)
	}
	run := func(ok bool, args ...string) string {
		t.Helper()
		cmd := exec.Command(cli, args...)
		cmd.Dir = work.dir
		var diag bytes.Buffer
		cmd.Stderr = &diag
		out, err := cmd.Output()
		if (err == nil) != ok {
			t.Fatalf("%v: %v\n%s\n%s", args, err, out, diag.String())
		}
		if !ok {
			return diag.String()
		}
		return string(out)
	}
	if out := run(true, "list", "--config", relative, "--rules", "./rule.yaml"); !strings.HasPrefix(out, "local  ") {
		t.Fatalf("命令行规则覆盖配置：%q", out)
	}
	if out := run(true, "list", "--config", relative, "--rules", ""); out != "" {
		t.Fatalf("显式空 --rules 仍列出了配置的来源：%q", out)
	}
	args := []string{"--config", relative, "run", "--tool", "test", "--function", "run"}
	if out := run(true, append(args, "--dry-run")...); !strings.Contains(out, "createFile") {
		t.Fatalf("预览没有列出写文件步骤：%q", out)
	}
	if _, err := os.Stat(filepath.Join(work.dir, "marker")); !os.IsNotExist(err) {
		t.Fatalf("预览产生了文件或检查失败：%v", err)
	}
	if out := run(true, append(args, "--answers", "answers.json")...); out != "来自工作目录\n" {
		t.Fatalf("自动填表结果：%q", out)
	}
	work.assertFile("marker", "来自工作目录")
	for _, args := range [][]string{{"-h"}, {"list", "--config", "missing.json", "--help"}, {"run", "-h"}} {
		out := run(true, args...)
		if !strings.Contains(out, "--config FILE") || !strings.Contains(out, filepath.Join(filepath.Dir(cli), "scriptpanel.json")) {
			t.Errorf("帮助缺少配置路径：%q", out)
		}
	}
	if diag := run(false, "list", "--config", "missing.json"); !strings.Contains(diag, filepath.Join(work.dir, "missing.json")) {
		t.Fatalf("错误缺少配置文件路径：%q", diag)
	}
}

func TestCLIDryRunExpandsTemplateCalls(t *testing.T) {
	f := setup(t)
	rule := f.write("preview.yaml", `id: test
templates:
  outer:
    steps:
      - {id: inner, call: leaf}
  leaf:
    steps:
      - {id: write, use: createFile, params: {path: marker, content: executed}}
      - id: undo
        use: deleteFile
        params: {path: marker}
        when: {expr: 'steps.write.path != null'}
        rollbackFor: write
        rollbackForStatus: [success, failed]
functions:
  - id: run
    title: 模板预览
    steps:
      - {id: first, call: outer}
      - {id: second, call: outer, when: false}
      - {id: done, finish: {result: success, message: 完成}}
`)
	out := f.call(rule, "test", "run", true, nil, "--dry-run", "--log-level", "off")
	const want = `[预览] 模板预览
  first  call outer
    first.inner  call leaf
      first.inner.write  createFile
      first.inner.undo  deleteFile  [条件 steps.write.path != null]  [回滚 first.inner.write / success, failed]
  second  call outer  [条件 false]
    second.inner  call leaf
      second.inner.write  createFile
      second.inner.undo  deleteFile  [条件 steps.write.path != null]  [回滚 second.inner.write / success, failed]
  done  finish
`
	if out != want {
		t.Fatalf("预览结果不符：\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "marker")); !os.IsNotExist(err) {
		t.Fatalf("预览执行了模板中的文件操作：%v", err)
	}
}

func TestYAMLExpandedEnvironmentPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("需要隔离的 POSIX 登录配置")
	}
	f := setup(t)
	profile := f.write(".profile", "export PATH=\"${PATH}\"\n")
	env := []string{"HOME=" + f.dir, "SHELL=/bin/sh", "JAVA_HOME=/jdk one", "PATH=/usr/bin:/bin"}
	install := f.rule(`      - {id: add, use: setEnv, params: {scope: user, name: PATH, mode: prepend, value: '$JAVA_HOME/bin'}}
      - {id: last, use: setEnv, params: {scope: user, name: PATH, mode: append, value: '$JAVA_HOME/lib'}}
      - {id: path, use: getEnv, params: {scope: run, name: PATH}}
      - {id: record, use: createFile, params: {path: live-path, overwrite: true, content: {expr: 'steps.path.value'}}}`)
	for i := 0; i < 2; i++ {
		f.call(install, "test", "run", true, env)
		f.assertFile("live-path", "/jdk one/bin:/usr/bin:/bin:/jdk one/lib")
	}
	checkLogin := func(home, inherited, want string) {
		t.Helper()
		cmd := exec.Command("/bin/sh", "-lc", `JAVA_HOME=$2; PATH=$3; . "$1"; first=$PATH; . "$1"; [ "$PATH" = "$first" ] && printf '%s' "$PATH"`, "sh", profile, home, inherited)
		cmd.Env = env
		got, err := cmd.CombinedOutput()
		if err != nil || string(got) != want {
			t.Fatalf("登录 PATH=%q，期望 %q: %v", got, want, err)
		}
	}
	checkLogin("/jdk two", "/custom:/bin", "/jdk two/bin:/custom:/bin:/jdk two/lib")
	checkLogin("/jdk two", "/jdk two/bin:/custom", "/jdk two/bin:/jdk two/bin:/custom:/jdk two/lib")
	remove := f.rule(`      - {id: remove, use: setEnv, params: {scope: user, name: PATH, mode: remove, value: '$JAVA_HOME/bin'}}`)
	f.call(remove, "test", "run", true, env)
	checkLogin("/jdk two", "/jdk two/bin:/custom:/bin", "/jdk two/bin:/custom:/bin:/jdk two/lib")
}

func TestYAMLRebindsHandwrittenJavaPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("需要 POSIX profile")
	}
	for _, order := range []string{"cleanThenActivate", "claimThenChange"} {
		t.Run(order, func(t *testing.T) {
			f := setup(t)
			oldHome := filepath.Join(f.dir, "jdk-17")
			newHome := filepath.Join(f.dir, "jdk-21")
			for _, jdk := range []string{oldHome, newHome} {
				bin := filepath.Join(jdk, "bin")
				if err := os.MkdirAll(bin, 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(bin, "java"), []byte("#!/bin/sh\necho "+filepath.Base(jdk)+"\n"), 0755); err != nil {
					t.Fatal(err)
				}
			}
			profile := f.write(".profile", "export JAVA_HOME="+oldHome+"\nexport PATH=\"$JAVA_HOME/bin:$PATH\"\n")
			homeStep := fmt.Sprintf("      - {id: home, use: setEnv, params: {name: JAVA_HOME, mode: set, value: %q}}", newHome)
			pathStep := "      - {id: activate, use: setEnv, params: {name: PATH, mode: prepend, value: '$JAVA_HOME/bin'}}"
			steps := pathStep + "\n" + homeStep
			if order == "cleanThenActivate" {
				steps = "      - {id: clean, use: setEnv, params: {name: PATH, mode: remove, value: '$JAVA_HOME/bin'}}\n" + homeStep + "\n" + pathStep
			}
			rule := f.rule(steps)
			for _, current := range []string{oldHome, newHome} {
				env := []string{"SHELL=/bin/sh", "HOME=" + f.dir, "JAVA_HOME=" + current, "PATH=" + current + "/bin:/usr/bin:/bin"}
				f.call(rule, "test", "run", true, env)
				cmd := exec.Command("/bin/sh", "-c", `. "$1"; printf '%s\n%s\n' "$JAVA_HOME" "$PATH"; command -v java; java`, "sh", profile)
				cmd.Env = []string{"HOME=" + f.dir, "PATH=/usr/bin:/bin"}
				want := newHome + "\n" + newHome + "/bin:/usr/bin:/bin\n" + newHome + "/bin/java\njdk-21\n"
				if got, err := cmd.CombinedOutput(); err != nil || string(got) != want {
					t.Fatalf("运行后登录 shell 返回 %q，期望 %q, %v", got, want, err)
				}
			}
		})
	}
}

func TestEndpointCollectionWorkflow(t *testing.T) {
	f := setup(t)
	log := f.run(`      - {id: lines, value: [" ::1 ", "localhost:8080", " ::1 ", "invalid host"]}
      - {id: endpoints, value: {expr: 'distinct(filter(map(steps.lines, line, parseEndpoint(trim(line))), entry, entry != null))'}}
      - {id: hosts, value: {expr: 'map(steps.endpoints, entry, entry.host)'}}
      - id: done
        when: {expr: 'all(steps.hosts, host, trim(host) == host) && any(steps.endpoints, ep, ep.port == 8080) && first(steps.endpoints).kind == "ipv6" && last(steps.endpoints, ep, ep.port != null).kind == "hostname"'}
        finish: {result: success, message: {expr: 'toJson(steps.hosts)'}}
      - {id: unexpected, finish: {result: failed, message: unexpected}}`, true)
	if !strings.Contains(log, `["::1","localhost"]`) {
		t.Fatal(log)
	}
}

func TestTextAndNumericConversionWorkflow(t *testing.T) {
	f := setup(t)
	log := f.run(`      - {id: domains, value: ["EXAMPLE.org", "example.ORG", "Api.EXAMPLE.org"]}
      - {id: names, value: {expr: 'distinct(map(steps.domains, domain, toLower(domain)))'}}
      - {id: port, value: {expr: 'toString(toNumber(" 00443 "))'}}
      - {id: done, finish: {result: success, message: {expr: 'concat(join(steps.names, ","), ":", steps.port, " / ", toUpper(convertBase(steps.port, 10, 16)))'}}}`, true)
	if !strings.Contains(log, "example.org,api.example.org:443 / 1BB") {
		t.Fatal(log)
	}
}

func TestCLIUsesCustomRuleLocaleWithEnglishInterface(t *testing.T) {
	f := setup(t)
	f.write("locale.yaml", `id: localized
title: {ja: 日本語, zh: 简体中文, en: English}
functions:
  - id: inspect
    title: {ja-JP: 地域項目, ja: 基本項目, en: English function}
    steps: []
`)
	cfg := f.write("config.json", `{"lang":"zh","ruleDirectory":"locale.yaml"}`)
	cmd := exec.Command(cli, "list", "--config", cfg, "--lang", "ja_JP.UTF-8")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "localized  日本語") || !strings.Contains(string(out), "inspect  地域項目") || !strings.Contains(string(out), "Privilege:") {
		t.Fatalf("自定义 YAML 语言与软件语言回退 %s，%v", out, err)
	}
}

func TestCLIUILanguageDoesNotChangeRuleText(t *testing.T) {
	f := setup(t)
	f.write("rule.yaml", `id: sample
title: {en: User rule, zh: 用户规则}
functions:
  - id: inspect
    steps:
      - id: form
        fields:
          - {key: sampleField, type: input, required: true}
      - id: done
        finish: {result: success, message: {en: Author result, zh: 作者结果}}
`)
	for _, tc := range []struct{ ui, rule, title, group, invalid, result string }{
		{"zh", "en", "User rule", "默认组", "必填", "Author result"},
		{"en", "zh", "用户规则", "Default", "required", "作者结果"},
	} {
		t.Run(tc.ui, func(t *testing.T) {
			cfg := f.write("ui.json", fmt.Sprintf(`{"lang":%q,"uiLanguage":%q,"ruleDirectory":"rule.yaml"}`, tc.rule, tc.ui))
			out, err := exec.Command(cli, "list", "--config", cfg).CombinedOutput()
			if err != nil || !strings.Contains(string(out), "sample  "+tc.title) || !strings.Contains(string(out), tc.group) {
				t.Fatalf("界面与规则语言没有分别生效 %s，%v", out, err)
			}
			cmd := exec.Command(cli, "run", "--config", cfg, "--tool", "sample", "--function", "inspect")
			cmd.Stdin = strings.NewReader("\nvalid\n")
			out, err = cmd.CombinedOutput()
			if err != nil || !strings.Contains(strings.ToLower(string(out)), tc.invalid) || !strings.Contains(string(out), "sampleField") || !strings.Contains(string(out), tc.result) {
				t.Fatalf("字段校验未按软件语言报告 %s，%v", out, err)
			}
		})
	}
}
