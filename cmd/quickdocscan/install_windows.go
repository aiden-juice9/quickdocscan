//go:build windows

package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"quickdocscan/internal/app"
	"quickdocscan/internal/button"
	"quickdocscan/internal/i18n"
)

// Per-user installation, no administrator rights:
//   - program file in %LOCALAPPDATA%\Programs\Quick Document Scan
//   - Start menu shortcut (indexed by Windows Search)
//   - autostart entry
//   - entry in "Installed apps"
//
// Taking over the scan button changes a setting of the scanner driver and
// is the only step that asks for administrator rights.
const (
	appName      = "Quick Document Scan"
	exeName      = "quickdocscan.exe"
	runKey       = `Software\Microsoft\Windows\CurrentVersion\Run`
	uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\QuickDocumentScan`
	appPathsKey  = `Software\Microsoft\Windows\CurrentVersion\App Paths\` + exeName
)

func installDir() string {
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", appName)
}

func shortcutPath() string {
	return filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs`, appName+".lnk")
}

var procMessageBox = windows.NewLazySystemDLL("user32.dll").NewProc("MessageBoxW")

// dialogLang returns the texts and the language of the installer dialogs
// and of the shortcut: the language setting in config.toml if it names an
// available language, otherwise the display language of the system.
func dialogLang() (*i18n.Bundle, string) {
	b := i18n.Default()
	setting := i18n.Auto
	if dirs, err := app.DefaultDirs(); err == nil {
		setting = app.ReadLanguage(dirs.ConfigFile())
	}
	return b, b.Resolve(setting)
}

const (
	mbOK       = 0x00
	mbYesNo    = 0x04
	mbError    = 0x10
	mbQuestion = 0x20
	mbInfo     = 0x40
	idYes      = 6
)

// messageBox shows a dialog titled with the program name and returns the
// id of the button the user chose.
func messageBox(text string, flags uintptr) int {
	t, _ := windows.UTF16PtrFromString(text)
	c, _ := windows.UTF16PtrFromString(appName)
	r, _, _ := procMessageBox.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), flags)
	return int(r)
}

// isSetup reports whether the program file is named like an installer,
// for example QuickDocumentScan-Setup.exe.
func isSetup() bool {
	exe, err := os.Executable()
	return err == nil && strings.Contains(strings.ToLower(filepath.Base(exe)), "setup")
}

// setup asks for confirmation, installs and reports a failure in a dialog.
func setup() error {
	b, lang := dialogLang()
	ask := b.T(lang, "install.ask", "name", appName) + "\n\n" + b.T(lang, "install.autostart")
	if messageBox(ask, mbYesNo|mbQuestion) != idYes {
		return nil
	}
	if err := install(nil); err != nil {
		messageBox(b.T(lang, "install.failed")+"\n\n"+err.Error(), mbOK|mbError)
		return err
	}
	return nil
}

// install stops a running instance, copies the program file to the
// install directory, writes the registry entries and the shortcut, offers
// to take over the scan button and starts the installed program.
func install(args []string) error {
	fs := flag.NewFlagSet("install", flag.ExitOnError)
	noStart := fs.Bool("no-start", false, "do not start the program after installing")
	buttonMode := fs.String("button", "ask", "scan button while Windows still listens for it: ask, take or leave")
	fs.Parse(args)

	src, err := os.Executable()
	if err != nil {
		return err
	}
	dir := installDir()
	dst := filepath.Join(dir, exeName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	stopRunning(dst)
	if !strings.EqualFold(src, dst) {
		if err := copyFile(src, dst); err != nil {
			return fmt.Errorf("%s: %w", dst, err)
		}
	}

	if err := setString(runKey, appName, `"`+dst+`" run`); err != nil {
		return err
	}
	if err := setString(appPathsKey, "", dst); err != nil {
		return err
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, uninstallKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	size := uint32(0)
	if st, err := os.Stat(dst); err == nil {
		size = uint32(st.Size() / 1024)
	}
	for name, value := range map[string]string{
		"DisplayName":          appName,
		"DisplayVersion":       strings.TrimPrefix(version, "v"),
		"DisplayIcon":          dst,
		"Publisher":            appName,
		"InstallLocation":      dir,
		"UninstallString":      `"` + dst + `" uninstall`,
		"QuietUninstallString": `"` + dst + `" uninstall -quiet`,
	} {
		if err := k.SetStringValue(name, value); err != nil {
			return err
		}
	}
	// EstimatedSize is in kilobytes.
	for name, value := range map[string]uint32{"NoModify": 1, "NoRepair": 1, "EstimatedSize": size} {
		if err := k.SetDWordValue(name, value); err != nil {
			return err
		}
	}
	b, lang := dialogLang()
	if err := writeShortcut(shortcutPath(), dst, dir, b.T(lang, "shortcut.description")); err != nil {
		return err
	}

	fmt.Println("Installed:", dst)
	fmt.Println("Start menu entry:", shortcutPath())
	offerButton(*buttonMode)
	if *noStart {
		return nil
	}
	return start(dst)
}

// uninstall stops a running instance, offers to give the scan button
// back and removes the registry entries, the shortcut and the program
// file. Settings, the spool and scanned
// documents stay.
func uninstall(args []string) error {
	fs := flag.NewFlagSet("uninstall", flag.ExitOnError)
	quiet := fs.Bool("quiet", false, "no confirmation and no message")
	fs.Parse(args)

	b, lang := dialogLang()
	kept := b.T(lang, "uninstall.kept")
	if !*quiet {
		ask := b.T(lang, "uninstall.ask", "name", appName) + "\n\n" + kept
		if messageBox(ask, mbYesNo|mbQuestion) != idYes {
			return nil
		}
	}

	dir := installDir()
	dst := filepath.Join(dir, exeName)
	stopRunning(dst)
	if !*quiet {
		returnButton()
	}

	if k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE); err == nil {
		k.DeleteValue(appName)
		k.Close()
	}
	registry.DeleteKey(registry.CURRENT_USER, appPathsKey)
	registry.DeleteKey(registry.CURRENT_USER, uninstallKey)
	if err := os.Remove(shortcutPath()); err != nil && !os.IsNotExist(err) {
		return err
	}

	// A running program file cannot delete itself. When uninstall runs
	// from the install directory, the command interpreter deletes the
	// file about two seconds after this process ends, then removes the
	// directory if it is empty.
	self, _ := os.Executable()
	if strings.EqualFold(self, dst) {
		script := fmt.Sprintf(`ping -n 3 127.0.0.1 >nul & del /f /q "%s" & rmdir "%s"`, dst, dir)
		cmd := exec.Command(os.Getenv("ComSpec"))
		cmd.SysProcAttr = &syscall.SysProcAttr{
			CmdLine:       `/d /c "` + script + `"`,
			HideWindow:    true,
			CreationFlags: windows.CREATE_NEW_PROCESS_GROUP,
		}
		if err := cmd.Start(); err == nil {
			cmd.Process.Release()
		}
	} else {
		os.Remove(dst)
		os.Remove(dir)
	}

	fmt.Println("Removed. Your settings and scanned documents are kept.")
	if !*quiet {
		messageBox(b.T(lang, "uninstall.done", "name", appName)+"\n\n"+kept, mbOK|mbInfo)
	}
	return nil
}

// setString writes a string value below HKEY_CURRENT_USER. An empty name
// sets the default value of the key.
func setString(key, name, value string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, key, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue(name, value)
}

// copyFile replaces dst with a copy of src. It retries for five seconds
// while dst is locked.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	var out *os.File
	for try := 0; try < 25; try++ {
		if out, err = os.Create(dst); err == nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// writeShortcut creates a .lnk file through the Windows Script Host. The
// paths and the description are passed in environment variables.
func writeShortcut(link, target, dir, description string) error {
	const ps = `$s=(New-Object -ComObject WScript.Shell).CreateShortcut($env:QDS_LINK);` +
		`$s.TargetPath=$env:QDS_TARGET;$s.WorkingDirectory=$env:QDS_DIR;` +
		`$s.IconLocation=$env:QDS_TARGET+',0';$s.Description=$env:QDS_TEXT;$s.Save()`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", ps)
	cmd.Env = append(os.Environ(), "QDS_LINK="+link, "QDS_TARGET="+target, "QDS_DIR="+dir,
		"QDS_TEXT="+description)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %v: %s", link, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// start launches exe without arguments, detached from this process. The
// window it opens starts the service. From a process with administrator
// rights the Windows shell starts the program, with the rights of the
// logged-in user.
func start(exe string) error {
	if button.Elevated() {
		shell := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "explorer.exe"), exe)
		if err := shell.Start(); err != nil {
			return err
		}
		return shell.Process.Release()
	}
	cmd := exec.Command(exe)
	cmd.Dir = filepath.Dir(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// stopRunning asks the service to quit through its API, waits up to three
// seconds for the processes running from exe to exit, and terminates the
// ones that are left.
func stopRunning(exe string) {
	quitService(options{})
	deadline := time.Now().Add(3 * time.Second)
	for {
		pids := processesOf(exe)
		if len(pids) == 0 {
			return
		}
		if time.Now().After(deadline) {
			for _, pid := range pids {
				if h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pid); err == nil {
					windows.TerminateProcess(h, 1)
					windows.WaitForSingleObject(h, 3000)
					windows.CloseHandle(h)
				}
			}
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// processesOf returns the ids of all processes whose image file is exe,
// except the current process.
func processesOf(exe string) []uint32 {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var pids []uint32
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if e.ProcessID == uint32(os.Getpid()) || !strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), filepath.Base(exe)) {
			continue
		}
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, e.ProcessID)
		if err != nil {
			continue
		}
		buf := make([]uint16, windows.MAX_PATH*4)
		n := uint32(len(buf))
		if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) == nil && strings.EqualFold(windows.UTF16ToString(buf[:n]), exe) {
			pids = append(pids, e.ProcessID)
		}
		windows.CloseHandle(h)
	}
	return pids
}
