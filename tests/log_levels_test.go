package tests

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
)

func TestCLILogLevelOffPreservesExitAndYAMLMessage(t *testing.T) {
	f := setup(t)
	for _, tc := range []struct{ name, steps, message string }{
		{"step-and-rollback", `      - {id: request, use: readFile, params: {path: missing-request}}
      - {id: undo, rollbackFor: request, rollbackForStatus: failed, use: readFile, params: {path: missing-rollback}}`, ""},
		{"finish-and-rollback", `      - {id: setup, value: ok}
      - {id: undo, rollbackFor: setup, use: readFile, params: {path: missing-rollback}}
      - {id: stop, finish: {result: failed, message: 请稍后重试}}`, "failed: 请稍后重试"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rule := f.rule(tc.steps)
			cmd := exec.Command(cli, "--log-level", "off", "run", "--rules", rule, "--tool", "test", "--function", "run")
			cmd.Dir = f.dir
			var output, diagnostics bytes.Buffer
			cmd.Stdout, cmd.Stderr = &output, &diagnostics
			err := cmd.Run()
			if err == nil || cmd.ProcessState.ExitCode() != 1 || output.Len() != 0 || strings.TrimSpace(diagnostics.String()) != tc.message {
				t.Fatalf("exit=%v stdout=%q stderr=%q", err, output.String(), diagnostics.String())
			}
		})
	}
}
