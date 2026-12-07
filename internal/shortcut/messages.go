package shortcut

import (
	"fmt"

	"scriptpanel/internal/i18n"
)

var ErrPlatformRequired = shortcutMessage("shortcut.platform_required")

// errors.Is/As 仍可访问底层系统错误，界面则按自己的语言格式化操作和路径。
type messageError struct {
	error
	key  string
	args []any
}

func shortcutMessage(key string, args ...any) error {
	return &messageError{error: fmt.Errorf(i18n.Text("en", key), args...), key: key, args: args}
}

func (e *messageError) Unwrap() error { return e.error }
func (e *messageError) LocalizedText(locale string) string {
	return fmt.Errorf(i18n.Text(locale, e.key), e.args...).Error()
}
