//go:build windows

package window

import "testing"

func TestLocalDir(t *testing.T) {
	dir := t.TempDir()
	if got := localDir(dir); got != dir {
		t.Errorf("local folder rejected: %q", got)
	}
	for _, bad := range []string{
		"", "scans", `\\server\share`, "//server/share", `\\?\UNC\server\share`,
		`C:`, `1:\x`, dir + `\does-not-exist`, "http://example.com/", `C:\\server\x`,
	} {
		if got := localDir(bad); got != "" {
			t.Errorf("%q was accepted", bad)
		}
	}
}
