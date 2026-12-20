//go:build windows

// Package button controls who receives the button events of a scanner:
// the still image service of Windows, which starts the software registered
// for the device, or a program that reads the interrupt endpoint itself.
package button

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	// imageClass is the device setup class of scanners and cameras.
	imageClass = "{6bdd1fc6-810f-11d0-bec7-08002be2092f}"
	enumUSB    = `SYSTEM\CurrentControlSet\Enum\USB`
	classRoot  = `SYSTEM\CurrentControlSet\Control\Class`
	// savedKey holds one DWORD per changed driver key: the Capabilities
	// value before the change, named like the driver key.
	savedKey = `SOFTWARE\QuickDocumentScan\Button`
	// notifications is the bit of Capabilities that says the device
	// reports events (STI_GENCAP_NOTIFICATIONS).
	notifications = 0x1
	// imageService is the still image service of Windows.
	imageService = "stisvc"
)

// Instance is one installed instance of the scanner. Windows creates one
// per USB port the device was connected to.
type Instance struct {
	// Driver is the driver key below Control\Class, for example
	// {6bdd1fc6-810f-11d0-bec7-08002be2092f}\0000.
	Driver       string
	Name         string
	Capabilities uint32
}

// Events reports whether Windows listens for the buttons of the instance.
func (i Instance) Events() bool { return i.Capabilities&notifications != 0 }

// Instances lists the installed instances of the USB device with the
// given vendor and product id. It needs no administrator rights.
func Instances(vid, pid uint16) ([]Instance, error) {
	root, err := registry.OpenKey(registry.LOCAL_MACHINE, enumUSB, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	devices, err := root.ReadSubKeyNames(-1)
	if err != nil {
		return nil, err
	}
	prefix := fmt.Sprintf("VID_%04X&PID_%04X", vid, pid)
	seen := map[string]bool{}
	var out []Instance
	for _, device := range devices {
		if !strings.HasPrefix(strings.ToUpper(device), prefix) {
			continue
		}
		dk, err := registry.OpenKey(registry.LOCAL_MACHINE, enumUSB+`\`+device, registry.ENUMERATE_SUB_KEYS)
		if err != nil {
			continue
		}
		serials, _ := dk.ReadSubKeyNames(-1)
		dk.Close()
		for _, serial := range serials {
			ik, err := registry.OpenKey(registry.LOCAL_MACHINE, enumUSB+`\`+device+`\`+serial, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			driver, _, err := ik.GetStringValue("Driver")
			ik.Close()
			if err != nil || !strings.HasPrefix(strings.ToLower(driver), imageClass) || seen[strings.ToLower(driver)] {
				continue
			}
			seen[strings.ToLower(driver)] = true
			ck, err := registry.OpenKey(registry.LOCAL_MACHINE, classRoot+`\`+driver, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			caps, _, err := ck.GetIntegerValue("Capabilities")
			name, _, _ := ck.GetStringValue("FriendlyName")
			ck.Close()
			if err != nil {
				continue
			}
			out = append(out, Instance{Driver: driver, Name: name, Capabilities: uint32(caps)})
		}
	}
	return out, nil
}

// Saved lists the driver keys that Take changed and Give has not restored.
// It needs no administrator rights.
func Saved() []string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, savedKey, registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	defer k.Close()
	names, _ := k.ReadValueNames(-1)
	return names
}

// Take switches off the events of every instance that has them, records
// the previous value and restarts the still image service. The result is
// the number of changed instances. It needs administrator rights.
func Take(vid, pid uint16) (int, error) {
	instances, err := Instances(vid, pid)
	if err != nil {
		return 0, err
	}
	changed := 0
	for _, inst := range instances {
		if !inst.Events() {
			continue
		}
		saved, _, err := registry.CreateKey(registry.LOCAL_MACHINE, savedKey, registry.SET_VALUE)
		if err != nil {
			return changed, err
		}
		err = saved.SetDWordValue(inst.Driver, inst.Capabilities)
		saved.Close()
		if err != nil {
			return changed, err
		}
		if err := setCapabilities(inst.Driver, inst.Capabilities&^notifications); err != nil {
			return changed, err
		}
		changed++
	}
	if changed == 0 {
		return 0, nil
	}
	return changed, restartImageService()
}

// Give switches the events back on for the instances that Take changed
// and removes the records. With all it also switches them on for every
// other instance of the device. It restarts the still image service and
// returns the number of changed instances. It needs administrator rights.
func Give(vid, pid uint16, all bool) (int, error) {
	changed := 0
	turnOn := func(driver string) error {
		ck, err := registry.OpenKey(registry.LOCAL_MACHINE, classRoot+`\`+driver, registry.QUERY_VALUE)
		if err != nil {
			// The instance no longer exists.
			return nil
		}
		caps, _, err := ck.GetIntegerValue("Capabilities")
		ck.Close()
		if err != nil || uint32(caps)&notifications != 0 {
			return nil
		}
		if err := setCapabilities(driver, uint32(caps)|notifications); err != nil {
			return err
		}
		changed++
		return nil
	}

	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, savedKey, registry.QUERY_VALUE|registry.SET_VALUE); err == nil {
		names, _ := k.ReadValueNames(-1)
		for _, driver := range names {
			before, _, err := k.GetIntegerValue(driver)
			if err == nil && uint32(before)&notifications != 0 {
				if err := turnOn(driver); err != nil {
					k.Close()
					return changed, err
				}
			}
			k.DeleteValue(driver)
		}
		k.Close()
		registry.DeleteKey(registry.LOCAL_MACHINE, savedKey)
	} else if !errors.Is(err, registry.ErrNotExist) {
		return 0, err
	}
	if all {
		instances, err := Instances(vid, pid)
		if err != nil {
			return changed, err
		}
		for _, inst := range instances {
			if err := turnOn(inst.Driver); err != nil {
				return changed, err
			}
		}
	}
	if changed == 0 {
		return 0, nil
	}
	return changed, restartImageService()
}

func setCapabilities(driver string, value uint32) error {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, classRoot+`\`+driver, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("%s: %w", driver, err)
	}
	defer k.Close()
	return k.SetDWordValue("Capabilities", value)
}

// restartImageService stops the still image service and starts it again.
// A service that is not running stays stopped.
func restartImageService() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(imageService)
	if err != nil {
		return err
	}
	defer s.Close()
	st, err := s.Query()
	if err != nil {
		return err
	}
	if st.State == svc.Stopped {
		return nil
	}
	if _, err := s.Control(svc.Stop); err != nil {
		return fmt.Errorf("stop %s: %w", imageService, err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		st, err = s.Query()
		if err != nil {
			return err
		}
		if st.State == svc.Stopped {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s did not stop", imageService)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err := s.Start(); err != nil {
		return fmt.Errorf("start %s: %w", imageService, err)
	}
	return nil
}

// Elevated reports whether the process runs with administrator rights.
func Elevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

type shellExecuteInfo struct {
	size       uint32
	mask       uint32
	hwnd       uintptr
	verb       *uint16
	file       *uint16
	parameters *uint16
	directory  *uint16
	show       int32
	instApp    uintptr
	idList     uintptr
	class      *uint16
	classKey   uintptr
	hotKey     uint32
	icon       uintptr
	process    windows.Handle
}

var procShellExecuteEx = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

// ErrDeclined is the result of RunElevated when the user refuses the
// administrator prompt.
var ErrDeclined = errors.New("administrator rights were refused")

// RunElevated starts this program again with administrator rights and the
// given arguments, waits for it and returns its exit code. Windows asks
// the user for consent.
func RunElevated(args ...string) (int, error) {
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = syscall.EscapeArg(a)
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(exe)
	params, _ := windows.UTF16PtrFromString(strings.Join(quoted, " "))
	const (
		seeMaskNoCloseProcess = 0x00000040
		seeMaskNoAsync        = 0x00000100
		swHide                = 0
		errorCancelled        = 1223
	)
	info := shellExecuteInfo{
		mask:       seeMaskNoCloseProcess | seeMaskNoAsync,
		verb:       verb,
		file:       file,
		parameters: params,
		show:       swHide,
	}
	info.size = uint32(unsafe.Sizeof(info))
	r, _, callErr := procShellExecuteEx.Call(uintptr(unsafe.Pointer(&info)))
	if r == 0 {
		if errno, ok := callErr.(syscall.Errno); ok && errno == errorCancelled {
			return 0, ErrDeclined
		}
		return 0, callErr
	}
	if info.process == 0 {
		return 0, errors.New("no process handle")
	}
	defer windows.CloseHandle(info.process)
	if _, err := windows.WaitForSingleObject(info.process, windows.INFINITE); err != nil {
		return 0, err
	}
	var code uint32
	if err := windows.GetExitCodeProcess(info.process, &code); err != nil {
		return 0, err
	}
	return int(code), nil
}
