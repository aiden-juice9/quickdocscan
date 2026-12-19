package i18n

import "strings"

// localeTag turns a POSIX locale such as de_DE.UTF-8@euro into the BCP 47
// tag de-DE. For C and POSIX the result is empty.
func localeTag(locale string) string {
	locale, _, _ = strings.Cut(locale, ".")
	locale, _, _ = strings.Cut(locale, "@")
	if locale == "" || locale == "C" || locale == "POSIX" {
		return ""
	}
	return strings.ReplaceAll(locale, "_", "-")
}
