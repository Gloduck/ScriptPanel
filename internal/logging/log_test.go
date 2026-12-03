package logging

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

func TestNamesReturnsIndependentThresholdList(t *testing.T) {
	want := []string{"debug", "info", "warn", "error", "off"}
	names := Names()
	if !slices.Equal(names, want) {
		t.Fatalf("日志等级顺序为 %q", names)
	}
	names[0] = "changed"
	if !slices.Equal(Names(), want) {
		t.Fatal("修改返回的列表影响了后续调用")
	}
}

func TestThresholdChangesOnExistingLogger(t *testing.T) {
	var output bytes.Buffer
	logger := New(&output, "", 0)
	for _, tc := range []struct {
		set  string
		want []Level
	}{
		{"", []Level{Info, Warn, Error}},
		{"DEBUG", []Level{Debug, Info, Warn, Error}},
		{" info ", []Level{Info, Warn, Error}},
		{"warn", []Level{Warn, Error}},
		{"error", []Level{Error}},
		{"off", nil},
	} {
		if tc.set != "" {
			if err := logger.SetLevel(tc.set); err != nil {
				t.Fatal(err)
			}
		}
		output.Reset()
		for level := Debug; level <= Off; level++ {
			logger.Logf(level, "message %d", level)
		}
		lines := strings.Split(strings.TrimSuffix(output.String(), "\n"), "\n")
		if output.Len() == 0 {
			lines = nil
		}
		if len(lines) != len(tc.want) {
			t.Fatalf("%q: %q", tc.set, output.String())
		}
		for i, level := range tc.want {
			if !strings.HasPrefix(lines[i], "["+names[level]+"] ") {
				t.Errorf("%q: %s", tc.set, lines[i])
			}
		}
	}
	if err := logger.SetLevel("not-a-level"); err == nil || logger.Enabled(Error) {
		t.Fatal("无效等级修改了已有的 off 设置")
	}
}
