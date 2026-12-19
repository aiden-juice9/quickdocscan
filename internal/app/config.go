package app

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"quickdocscan/internal/i18n"
)

type Config struct {
	TargetDir        string `toml:"target_dir" json:"targetDir"`
	NamePattern      string `toml:"name_pattern" json:"namePattern"`
	Listen           string `toml:"listen" json:"listen"`
	Language         string `toml:"language" json:"language"` // "auto" or the code of a file in web/lang
	ShowWindowOnScan bool   `toml:"show_window_on_scan" json:"showWindowOnScan"`
	KeepDays         int    `toml:"keep_days" json:"keepDays"`
	// KeepWindowLoaded preloads the window hidden when the service starts
	// and keeps it in memory after it is closed.
	KeepWindowLoaded bool `toml:"keep_window_loaded" json:"keepWindowLoaded"`
	// TrayIcon shows the program in the notification area of the taskbar.
	TrayIcon bool `toml:"tray_icon" json:"trayIcon"`

	Scan   ScanConfig   `toml:"scan" json:"scan"`
	Pages  PagesConfig  `toml:"pages" json:"pages"`
	OCR    OCRConfig    `toml:"ocr" json:"ocr"`
	Device DeviceConfig `toml:"device" json:"device"`
}

type ScanConfig struct {
	DPI          int     `toml:"dpi" json:"dpi"`
	Color        string  `toml:"color" json:"color"` // color or gray
	Duplex       bool    `toml:"duplex" json:"duplex"`
	JPEGQuality  int     `toml:"jpeg_quality" json:"jpegQuality"`
	PageWidthMM  float64 `toml:"page_width_mm" json:"pageWidthMM"`
	PageHeightMM float64 `toml:"page_height_mm" json:"pageHeightMM"`
	Deskew       bool    `toml:"deskew" json:"deskew"`
	BackRotate   int     `toml:"back_rotate" json:"backRotate"`
}

type PagesConfig struct {
	DropBlank       bool    `toml:"drop_blank" json:"dropBlank"`
	BlankInkPercent float64 `toml:"blank_ink_percent" json:"blankInkPercent"`
	SeparatorSheet  bool    `toml:"separator_sheet" json:"separatorSheet"`
	// AutoRotate turns each page to the rotation at which its text reads
	// upright.
	AutoRotate bool `toml:"auto_rotate" json:"autoRotate"`
	// AppendSeconds is the append mode: a document stays open this long
	// after the scan, and the next scan appends to it. 0 is off, -1
	// means: open until the user finishes the document.
	AppendSeconds int `toml:"append_seconds" json:"appendSeconds"`
}

type OCRConfig struct {
	Enabled  bool   `toml:"enabled" json:"enabled"`
	Language string `toml:"language" json:"language"`
}

type DeviceConfig struct {
	VendorID  uint16 `toml:"vendor_id" json:"vendorID"`
	ProductID uint16 `toml:"product_id" json:"productID"`
	// Button packets as hex prefixes. The DS-410 sends 0101… for the
	// green button and 0200… for the red one. With an empty start list
	// every packet that is no stop packet starts the scan.
	StartPackets []string `toml:"start_packets" json:"startPackets"`
	StopPackets  []string `toml:"stop_packets" json:"stopPackets"`
}

func DefaultConfig() Config {
	home, _ := os.UserHomeDir()
	target := filepath.Join(home, "Documents", "Scans")
	return Config{
		TargetDir:        target,
		NamePattern:      "img{DD}{MM}{YYYY}_{NNNN}",
		Listen:           "127.0.0.1:47410",
		Language:         i18n.Auto,
		ShowWindowOnScan: true,
		KeepWindowLoaded: true,
		TrayIcon:         true,
		KeepDays:         14,
		Scan: ScanConfig{
			DPI: 300, Color: "color", Duplex: true, JPEGQuality: 90,
			PageWidthMM: 210, PageHeightMM: 297, Deskew: true,
		},
		Pages:  PagesConfig{DropBlank: true, BlankInkPercent: 0.15, SeparatorSheet: true, AutoRotate: true},
		OCR:    OCRConfig{Enabled: true, Language: "de-DE"},
		Device: DeviceConfig{VendorID: 0x04B8, ProductID: 0x0165, StartPackets: []string{"0101"}, StopPackets: []string{"0200"}},
	}
}

// Dirs are the folders of the service.
type Dirs struct {
	Config string // settings
	Data   string // spool and log
}

func DefaultDirs() (Dirs, error) {
	cfg, err := os.UserConfigDir()
	if err != nil {
		return Dirs{}, err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return Dirs{}, err
	}
	return Dirs{Config: filepath.Join(cfg, "quickdocscan"), Data: filepath.Join(cache, "quickdocscan")}, nil
}

func (d Dirs) ConfigFile() string { return filepath.Join(d.Config, "config.toml") }
func (d Dirs) Spool() string      { return filepath.Join(d.Data, "spool") }
func (d Dirs) LogFile() string    { return filepath.Join(d.Data, "quickdocscan.log") }

// LoadConfig reads the settings. If the file is missing, it creates it
// with the default values.
func LoadConfig(path string) (Config, error) {
	cfg := DefaultConfig()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return cfg, SaveConfig(path, cfg)
	}
	if err != nil {
		return cfg, err
	}
	if err := toml.Unmarshal(b, &cfg); err != nil {
		return cfg, fmt.Errorf("settings %s: %w", path, err)
	}
	return cfg, cfg.Validate()
}

// ReadLanguage returns the language setting from the settings file. It
// returns i18n.Auto if the file is missing, not readable or has no such
// setting. It does not create the file.
func ReadLanguage(path string) string {
	var in struct {
		Language string `toml:"language"`
	}
	b, err := os.ReadFile(path)
	if err != nil || toml.Unmarshal(b, &in) != nil || in.Language == "" {
		return i18n.Auto
	}
	return in.Language
}

func SaveConfig(path string, cfg Config) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var b bytes.Buffer
	if err := toml.NewEncoder(&b).Encode(cfg); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b.Bytes(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (c Config) Validate() error {
	switch {
	case c.Scan.DPI < 75 || c.Scan.DPI > 600:
		return i18n.E("error.config.dpi", "dpi", c.Scan.DPI)
	case c.Scan.Color != "color" && c.Scan.Color != "gray":
		return i18n.E("error.config.color", "value", strconv.Quote(c.Scan.Color))
	case c.Scan.BackRotate%90 != 0:
		return i18n.E("error.config.backRotate")
	case c.Pages.AppendSeconds < -1 || c.Pages.AppendSeconds > 3600:
		return i18n.E("error.config.append")
	}
	// Language is not checked here. i18n.Bundle.Resolve treats an unknown
	// value like "auto".
	return CheckTargetDir(c.TargetDir)
}

// CheckLanguage accepts "auto" and the codes of the available languages.
func CheckLanguage(value string) error {
	if value != i18n.Auto && !i18n.Default().Has(value) {
		return i18n.E("error.config.language", "value", strconv.Quote(value))
	}
	return nil
}

// CheckTargetDir accepts only absolute folders on a local drive. It
// rejects network paths (\\server\share) and URLs. Windows logs in to
// the server of a network path when it opens the path.
func CheckTargetDir(dir string) error {
	switch {
	case dir == "":
		return i18n.E("error.target.missing")
	case strings.HasPrefix(dir, `\\`) || strings.HasPrefix(dir, "//"):
		return i18n.E("error.target.network")
	case strings.Contains(dir, "://"):
		return i18n.E("error.target.url")
	case !filepath.IsAbs(dir):
		return i18n.E("error.target.relative")
	}
	if st, err := os.Stat(dir); err == nil && !st.IsDir() {
		return i18n.E("error.target.file", "path", dir)
	}
	return nil
}
