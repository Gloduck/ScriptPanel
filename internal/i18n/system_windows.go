//go:build windows

package i18n

import "golang.org/x/sys/windows"

func systemLocales() []string {
	// Windows 的“显示语言”可以与日期、货币等区域格式不同。
	preferred, _ := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	return preferred
}
