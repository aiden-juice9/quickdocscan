//go:build !windows

package i18n

import "os"

// systemLanguages reads the language from the environment. The first
// variable that is set counts, in the order LC_ALL, LC_MESSAGES, LANG.
func systemLanguages() []string {
	for _, name := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(name); v != "" {
			if tag := localeTag(v); tag != "" {
				return []string{tag}
			}
			return nil
		}
	}
	return nil
}
