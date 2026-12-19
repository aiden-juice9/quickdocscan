# Quick Document Scan

A small, fast scan service for the **Epson DS-410** sheet-fed scanner on Windows.
Press the green button on the scanner and a searchable PDF lands in your scan folder.

![The window with two saved documents](docs/screenshot-documents.png)

## The problem

The DS-410 is a quick little scanner. The software that ships with it is **PAINFULLY slow**.

You put a stack of paper into the feeder and press the green button. Nothing happens. The scanner sits there. Somewhere on the PC an event manager wakes up, which wakes up a job runner, which wakes up Document Capture Pro, which shows a splash screen. You wait. You look at the paper. The paper looks back at you. You could have typed the letter out by hand by now.

Then it scans one stack, and it gets worse:

- **Every scan starts the whole chain again.** For the next stack you restart the software first. Every single time.
- **Automatic document separation had to be switched off.** It did not do its job, so a stack of five letters became one PDF that you split by hand afterwards.
- **The red stop button is a suggestion.** The software decides when it has heard you.
- **Blank back sides stay in the PDF.** Scan double-sided and half of your pages are white.

All of that for a device that can pull a sheet through in a few seconds.

## What this does instead

Quick Document Scan talks to the scanner directly and stays in the background, ready. There is nothing to start when you press the button.

Measured on the real device (one double-sided A4 sheet, 300 dpi, colour): both pages were on disk **5.4 seconds** after the button press. The window opens in about **0.1 seconds**, because it is already loaded.

- **Green button starts, red button stops**, the moment you press them.
- **No restart between stacks.** Put in the next stack and press the button again.
- **Searchable PDFs.** Text recognition uses the OCR engine that is built into Windows. Nothing leaves your machine.
- **Blank pages are dropped.** Empty back sides are detected and sorted out. You can bring any of them back with one click.
- **Document separation that works.** Split a stack at any page in the preview, or let a separator sheet do it.
- **Forgot a page?** In append mode a document stays open after the scan. Press the green button again and the new pages go into the same PDF. The red button finishes it.
- **Pages the right way up.** A page that went in upside down or sideways is turned so that its text reads upright.
- **Live preview.** Pages appear while the stack is still running. Rotate, remove, split and rename before or after saving.
- **Its own window.** A frameless WebView2 window, plus an icon in the notification area. No browser tab.
- **A real folder picker** for the target folder, which can be a synced cloud folder.

![A scan in progress](docs/screenshot-scanning.png)

## How it works

- **No kernel driver.** Windows already binds the scanner to its generic `usbscan.sys` driver. The service opens that device and speaks Epson's ESC/I-2 protocol over the bulk endpoints.
- **Buttons** arrive as 8-byte packets on the interrupt endpoint. The service listens for them all the time.
- **PDFs** are written by a small built-in writer. The JPEG data from the scanner goes into the file unchanged, with an invisible text layer on top.
- **The interface** is a local web page served on `127.0.0.1` only. Access needs a random token that only your user account can read.
- **Written in Go**, without cgo. One executable, no installer.

A simulated scanner is built in, so you can try everything without the hardware (the screenshots above were made with it).

## Requirements

- Windows 10 or 11 with the WebView2 runtime (part of Windows 11)
- An Epson DS-410, connected by USB, with the Epson driver installed
- Go 1.27 or newer to build

## Install

Download `QuickDocumentScan-Setup.exe` from the [releases](../../releases) and run it. It asks once and then:

- copies the program to `%LOCALAPPDATA%\Programs\Quick Document Scan`
- adds a Start menu entry, so Windows Search finds it
- starts the service with Windows
- adds an entry to "Installed apps", from where it can be removed again

The installation is per user and needs no administrator rights. Running a newer installer replaces the old version. Removing the program keeps your settings and your scanned documents.

The file is not signed. Windows SmartScreen shows a warning on the first start. Choose "More info" and "Run anyway", or build the program yourself.

`quickdocscan-portable.zip` contains the same program without installation.

## Build and run

```bash
bash build.sh            # bin/quickdocscan.exe and bin/quickdocscanc.exe
bash build.sh release    # also dist/QuickDocumentScan-Setup.exe and the portable archive
```

`quickdocscan.exe` has no console window. `quickdocscanc.exe` is the same program with a console, for diagnostics. The installer is the same program again: started under a name that contains "setup", it installs itself.

```text
quickdocscan              open the window (starts the service if needed)
quickdocscan run          run the service in the background
quickdocscan run -sim     the same, with the simulated scanner
quickdocscan quit         stop the running service
quickdocscanc probe       query the device and show button packets
quickdocscan install      install for the current user
quickdocscan uninstall    remove it again
```

A release is built by GitHub Actions when a tag like `v1.0.0` is pushed.

### Freeing the scanner button

As long as Epson's own software listens for the button, it will start as well. Epson Event Manager registers itself as the handler for the scanner's device events. To hand the button over, either uninstall Epson Event Manager and Document Capture Pro, or switch off the event capability of the device in the registry. The installer does not do this for you yet.

## Settings

Most settings are in the window. All of them are in `%APPDATA%\quickdocscan\config.toml`:

```toml
target_dir = 'D:\Scans'
name_pattern = "img{DD}{MM}{YYYY}_{NNNN}"
listen = "127.0.0.1:47410"
language = "auto"    # or a language code such as "en" or "de"
show_window_on_scan = true
keep_window_loaded = true
tray_icon = true
keep_days = 14

[scan]
dpi = 300
color = "color"
duplex = true
jpeg_quality = 90

[pages]
drop_blank = true
auto_rotate = true     # turn each page so that its text reads upright
separator_sheet = false
append_seconds = 0   # keep a document open for more pages: seconds, or -1 until finished
```

The log and the page spool are in `%LOCALAPPDATA%\quickdocscan`.

## Languages

The interface comes in English and German. With the setting "Automatic" it follows the display language of Windows; any other choice under Settings → Language applies at once, without a restart. That covers the window, the messages, the menu of the notification area icon and the folder dialog.

Each language is one JSON file in [`web/lang`](web/lang). To add yours, copy `en.json`, translate the values and open a pull request. No code changes are needed, and a test checks the file. The details are in [docs/TRANSLATING.md](docs/TRANSLATING.md).

The log and the command line output are in English.

## Status

Early, and in daily use by exactly one person.

- Tested with one device: DS-410, firmware 1.11. Other ESC/I-2 scanners may work after adjusting `vendor_id`, `product_id` and the button packets, but none has been tried.
- The interface is in English and German. More languages are welcome, see [Languages](#languages).
- A Linux version is planned. The protocol code already builds there, the USB transport is missing.

## Licence

Not chosen yet. The gamma tables and the colour matrix in `internal/esci2/tables_ds410.go` are derived from the `epsonds` backend of the SANE project, which is published under the GPL. The licence of this project will have to be compatible with that.

The Poppins typeface in `web/` is under the SIL Open Font License, see `web/OFL-poppins.txt`.

## Disclaimer

This is an independent project. It is not affiliated with, endorsed by or supported by Seiko Epson Corporation. Epson and Document Capture Pro are trademarks of their owner.
