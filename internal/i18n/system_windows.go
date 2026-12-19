package i18n

import "golang.org/x/sys/windows"

// systemLanguages returns the display languages of the current user as
// Windows reports them: the chosen language first, then its fallbacks, as
// names such as de-DE.
func systemLanguages() []string {
	langs, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	if err != nil {
		return nil
	}
	return langs
}
