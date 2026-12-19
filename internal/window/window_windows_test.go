//go:build windows

package window

import "testing"

func TestLocalDir(t *testing.T) {
	dir := t.TempDir()
	if got := localDir(dir); got != dir {
		t.Errorf("lokaler Ordner abgelehnt: %q", got)
	}
	for _, bad := range []string{
		"", "scans", `\\server\freigabe`, "//server/freigabe", `\\?\UNC\server\freigabe`,
		`C:`, `1:\x`, dir + `\gibt-es-nicht`, "http://example.com/", `C:\\server\x`,
	} {
		if got := localDir(bad); got != "" {
			t.Errorf("%q wurde angenommen", bad)
		}
	}
}
