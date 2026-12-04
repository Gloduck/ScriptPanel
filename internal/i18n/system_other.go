//go:build !windows

package i18n

import "github.com/jeandeaual/go-locale"

func systemLocales() []string {
	preferred, _ := locale.GetLocales()
	return preferred
}
