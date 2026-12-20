//go:build windows

package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"

	"quickdocscan/internal/app"
	"quickdocscan/internal/button"
)

// deviceIDs returns the USB vendor and product id of the configured
// scanner. It reads the config file if there is one and does not create
// it.
func deviceIDs() (uint16, uint16) {
	dev := app.DefaultConfig().Device
	if dirs, err := app.DefaultDirs(); err == nil {
		if _, err := os.Stat(dirs.ConfigFile()); err == nil {
			if cfg, err := app.LoadConfig(dirs.ConfigFile()); err == nil {
				dev = cfg.Device
			}
		}
	}
	return dev.VendorID, dev.ProductID
}

// buttonControl says that this system lets the program take over the
// scan button.
const buttonControl = true

// takeButton lets the program receive the scan button. Without
// administrator rights it starts the step elevated and waits for it.
func takeButton(vid, pid uint16) error { return changeButton("take", vid, pid, false) }

// windowsListens reports whether Windows listens for the buttons of at
// least one installed instance of the scanner.
func windowsListens(vid, pid uint16) bool {
	instances, _ := button.Instances(vid, pid)
	for _, inst := range instances {
		if inst.Events() {
			return true
		}
	}
	return false
}

// buttonCmd implements the command "button":
//
//	button status  show who receives the scan button
//	button take    let this program receive it
//	button give    give it back to Windows; -all includes instances that
//	               this program did not change
//
// take and give need administrator rights. Without them the command
// starts itself again elevated.
func buttonCmd(args []string) error {
	action := "status"
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		action, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("button", flag.ExitOnError)
	vidFlag := fs.Uint("vid", 0, "USB vendor id of the scanner (default: from the settings)")
	pidFlag := fs.Uint("pid", 0, "USB product id of the scanner (default: from the settings)")
	all := fs.Bool("all", false, "give: include instances that this program did not change")
	dialog := fs.Bool("dialog", false, "report a failure in a dialog")
	fs.Parse(args)

	vid, pid := deviceIDs()
	if *vidFlag != 0 {
		vid = uint16(*vidFlag)
	}
	if *pidFlag != 0 {
		pid = uint16(*pidFlag)
	}

	var err error
	switch action {
	case "status":
		return buttonStatus(vid, pid)
	case "take", "give":
		err = changeButton(action, vid, pid, *all)
	default:
		return fmt.Errorf("unknown button action %q (status, take, give)", action)
	}
	if err != nil && *dialog {
		b, lang := dialogLang()
		messageBox(b.T(lang, "button.failed")+"\n\n"+err.Error(), mbOK|mbError)
	}
	return err
}

func buttonStatus(vid, pid uint16) error {
	instances, err := button.Instances(vid, pid)
	if err != nil {
		return err
	}
	if len(instances) == 0 {
		fmt.Printf("No scanner with USB id %04x:%04x has been connected to this computer.\n", vid, pid)
		return nil
	}
	for _, inst := range instances {
		who := "this program"
		if inst.Events() {
			who = "Windows and the software registered for the scanner"
		}
		fmt.Printf("%s: the scan button goes to %s (capabilities 0x%02x)\n", inst.Name, who, inst.Capabilities)
	}
	if n := len(button.Saved()); n > 0 {
		fmt.Printf("%d instance(s) changed by this program; \"button give\" restores them.\n", n)
	}
	return nil
}

// changeButton runs take or give. Without administrator rights it starts
// the same command elevated and waits for it.
func changeButton(action string, vid, pid uint16, all bool) error {
	switch {
	case action == "take" && !windowsListens(vid, pid):
		fmt.Println("Nothing to do: Windows does not listen for the scan button.")
		return nil
	case action == "give" && !all && len(button.Saved()) == 0:
		fmt.Println("Nothing to do: this program has not changed the scanner settings.")
		return nil
	}
	if !button.Elevated() {
		args := []string{"button", action, "-dialog",
			"-vid", strconv.Itoa(int(vid)), "-pid", strconv.Itoa(int(pid))}
		if all {
			args = append(args, "-all")
		}
		code, err := button.RunElevated(args...)
		if err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("the step with administrator rights failed (exit code %d)", code)
		}
		fmt.Println("Done.")
		return nil
	}
	var n int
	var err error
	if action == "take" {
		n, err = button.Take(vid, pid)
	} else {
		n, err = button.Give(vid, pid, all)
	}
	if err != nil {
		return err
	}
	fmt.Printf("Changed %d instance(s).\n", n)
	return nil
}

// offerButton lets the program take over the scan button while Windows
// still listens for it. mode is "ask", "take" or "leave"; "ask" shows a
// question first. After a failure or a refused administrator prompt a
// dialog names the command that does it later.
func offerButton(mode string) {
	vid, pid := deviceIDs()
	if mode == "leave" || !windowsListens(vid, pid) {
		return
	}
	b, lang := dialogLang()
	if mode == "ask" {
		ask := b.T(lang, "install.button.ask", "name", appName) + "\n\n" +
			b.T(lang, "install.button.why", "name", appName) + "\n\n" +
			b.T(lang, "install.button.undo", "name", appName)
		if messageBox(ask, mbYesNo|mbQuestion) != idYes {
			return
		}
	}
	err := changeButton("take", vid, pid, false)
	if err == nil {
		return
	}
	messageBox(b.T(lang, "install.button.failed")+"\n\n"+b.T(lang, "install.button.later"), mbOK|mbInfo)
}

// returnButton offers to give the scan button back to Windows when this
// program has changed the scanner settings.
func returnButton() {
	if len(button.Saved()) == 0 {
		return
	}
	b, lang := dialogLang()
	ask := b.T(lang, "uninstall.button.ask") + "\n\n" + b.T(lang, "uninstall.button.why")
	if messageBox(ask, mbYesNo|mbQuestion) != idYes {
		return
	}
	vid, pid := deviceIDs()
	if err := changeButton("give", vid, pid, false); err != nil {
		fmt.Fprintln(os.Stderr, "quickdocscan:", err)
	}
}
