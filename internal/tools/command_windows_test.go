package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBatchCommandArguments(t *testing.T) {
	if os.Getenv("SCRIPTPANEL_SHOW_BATCH_ARGS") == "1" {
		i := slices.Index(os.Args, "--")
		if i < 0 {
			os.Exit(1)
		}
		json.NewEncoder(os.Stdout).Encode(os.Args[i+1:])
		os.Exit(23)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "space & %TEMP% !")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	r := New()
	r.environment["PATH"] = dir
	r.environment["SCRIPTPANEL_SHOW_BATCH_ARGS"] = "1"
	r.environment["SCRIPTPANEL_TEST_EXE"] = exe
	r.environment["__SCRIPTPANEL_PERCENT"] = "keep"
	const script = "@echo off\r\n\"%SCRIPTPANEL_TEST_EXE%\" -test.run=^TestBatchCommandArguments$ -- %*\r\n"
	for _, ext := range []string{".cmd", ".bat", ""} {
		if err := os.WriteFile(filepath.Join(dir, "mvn"+ext), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"-v", "", "C:\\directory\\", "a b", "中文", "a&b", "a|b", "a!b", "a^b", "%TEMP%", "--key=value", "a,b;c"}
	var args []any
	for _, arg := range want {
		args = append(args, arg)
	}
	for _, ext := range []string{".bat", ".cmd"} {
		r.environment["PATHEXT"] = ext + ";.exe"
		out, err := r.Call(context.Background(), "commandExists", Params{"command": "mvn"})
		if err != nil || !strings.EqualFold(out.(Params)["path"].(string), filepath.Join(dir, "mvn"+ext)) {
			t.Fatalf("查询得到 %v，错误 %v", out, err)
		}
		out, err = r.Call(context.Background(), "runCommand", Params{"command": "mvn", "args": args})
		if err != nil {
			t.Fatal(err)
		}
		result := out.(Params)
		var got []string
		if err := json.Unmarshal([]byte(result["stdout"].(string)), &got); err != nil || !slices.Equal(got, want) || result["exitCode"] != 23 {
			t.Fatalf("%s 参数 %#v，结果 %v，错误 %v", ext, got, result, err)
		}
	}
	for _, arg := range []string{"in\"quotes", "line\r\nbreak", "a b\\", strings.Repeat("x", 8192)} {
		if _, err := r.Call(context.Background(), "runCommand", Params{"command": "mvn", "args": []any{arg}}); err == nil {
			t.Fatal("接受了无法保真传递的批处理参数")
		}
	}
	if r.environment["__SCRIPTPANEL_PERCENT"] != "keep" {
		t.Fatal("子进程辅助变量改变了运行环境")
	}
}

func TestExplicitPowerShellReceivesCommand(t *testing.T) {
	r := New()
	powershell := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	if _, err := os.Stat(powershell); os.IsNotExist(err) {
		t.Skip("此 Windows 未安装 PowerShell")
	}
	const program = "$p = Start-Process -FilePath $env:ComSpec -ArgumentList '/d','/c','exit 7' -PassThru -Wait; exit $p.ExitCode"
	out, err := r.Call(context.Background(), "runCommand", Params{"command": powershell, "args": []any{"-NoProfile", "-NonInteractive", "-Command", program}})
	if err != nil || out.(Params)["exitCode"] != 7 {
		t.Fatalf("显式 PowerShell 调用结果 %v，错误 %v", out, err)
	}
}
