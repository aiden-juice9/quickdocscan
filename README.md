<p align="center">
  <img src="docs/banner.jpg" alt="Quick Document Scan: press the button, get the PDF" width="100%">
</p>

# Quick Document Scan

[![Licence: GPL-2.0](https://img.shields.io/badge/licence-GPL--2.0-2459E6)](LICENSE)
![Platform: Windows 10 and 11](https://img.shields.io/badge/platform-Windows%2010%20%7C%2011-2459E6)
![Written in Go](https://img.shields.io/badge/written%20in-Go-2459E6)
[![Latest release](https://img.shields.io/github/v/release/aiden-juice9/quickdocscan?color=2459E6&label=release)](../../releases/latest)
[![A Juice 9 project](https://img.shields.io/badge/a%20project%20by-Juice%209-FF2E88)](https://juice9.org)

Free, open source **scanner software for Windows**, built for the **Epson DS-410** sheet-fed document scanner.
Press the green button on the scanner and a **searchable PDF** lands in your scan folder a few seconds later.

It is a small alternative to Epson Scan 2, Epson ScanSmart and Document Capture Pro for one job: scan to PDF with OCR, right now, without starting anything first.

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
- **The button stays yours.** The installer offers to take the scan button away from the software that came with the scanner. If Windows hands it back later, the window says so and fixes it with one click.
- **Searchable PDFs.** Text recognition uses the OCR engine that is built into Windows. Nothing leaves your machine.
- **Blank pages are dropped.** Empty back sides are detected and sorted out. You can bring any of them back with one click.
- **Document separation that works.** Split a stack at any page in the preview, or let a separator sheet do it.
- **Forgot a page?** In append mode a document stays open after the scan. Press the green button again and the new pages go into the same PDF. The red button finishes it.
- **Pages the right way up.** A page that went in upside down or sideways is turned so that its text reads upright.
- **Live preview.** Pages appear while the stack is still running. Rotate, remove, split and rename before or after saving.
- **Its own window.** A frameless WebView2 window, plus an icon in the notification area. No browser tab.
- **A real folder picker** for the target folder. Any folder works, for example a synced cloud folder or the consume folder of paperless-ngx.

![A scan in progress](docs/screenshot-scanning.png)

## How it works

- **No kernel driver.** Windows already binds the scanner to its generic `usbscan.sys` driver. The service opens that device and speaks Epson's ESC/I-2 protocol over the bulk endpoints.
- **Buttons** arrive as 8-byte packets on the interrupt endpoint. The service listens for them all the time.
- **PDFs** are written by a small built-in writer. The JPEG data from the scanner goes into the file unchanged, with an invisible text layer on top.
- **The interface** is a local web page served on `127.0.0.1` only. Access needs a random token that only your user account can read.
- **Written in Go**, without cgo. One executable, which is also its own installer.

A simulated scanner is built in, so you can try everything without the hardware (the screenshots above were made with it).

## Requirements

- Windows 10 or 11 with the WebView2 runtime (part of Windows 11)
- An Epson DS-410, connected by USB, with the Epson driver installed
- Go 1.27 or newer to build

## Install

Download `QuickDocumentScan-Setup.exe` from the [latest release](../../releases/latest) and run it. It asks once and then:

- copies the program to `%LOCALAPPDATA%\Programs\Quick Document Scan`
- adds a Start menu entry, so Windows Search finds it
- starts the service with Windows
- adds an entry to "Installed apps", from where it can be removed again
- asks whether it should take over the scan button, see [Freeing the scanner button](#freeing-the-scanner-button)

The installation is per user and needs no administrator rights, except for taking over the scan button. Running a newer installer replaces the old version. Removing the program keeps your settings and your scanned documents.

The file is not signed. Windows SmartScreen shows a warning on the first start. Choose "More info" and "Run anyway", or build the program yourself.

`quickdocscan-portable.zip` contains the same program without installation.

## Build and run

```bash
bash build.sh            # bin/quickdocscan.exe and bin/quickdocscanc.exe
bash build.sh release    # also dist/QuickDocumentScan-Setup.exe and the portable archive
go test ./...            # all tests, no scanner needed
```

The version comes from `git describe`. `VERSION=v1.2.3 bash build.sh release` sets it by hand.

`quickdocscan.exe` has no console window. `quickdocscanc.exe` is the same program with a console, for diagnostics. The installer is the same program again: started under a name that contains "setup", it installs itself.

```text
quickdocscan              open the window (starts the service if needed)
quickdocscan run          run the service in the background
quickdocscan run -sim     the same, with the simulated scanner
quickdocscan quit         stop the running service
quickdocscanc probe       query the device and show button packets
quickdocscan install      install for the current user
quickdocscan uninstall    remove it again
quickdocscan button       show, take or give back the scan button
quickdocscan version      print the version
```

Options:

```text
run, ui     -data <folder>    keep settings and spool in this folder
            -sim              use the simulated scanner
            -trace            write every protocol message to the log
            -no-window        do not open a window when a scan starts
install     -button ask|take|leave    the scan button while Windows still listens (default: ask)
            -no-start         do not start the program after installing
uninstall   -quiet            no questions and no message; the scan button stays as it is
button give -all              include device entries that this program did not change
```

### Freeing the scanner button

As long as Windows listens for the scan button, it starts the software that is registered for the scanner, and Epson's software starts as well. The installer notices this and asks whether Quick Document Scan should take over the button. If you agree, it switches off the event notification in the settings of the scanner driver. This is the only step that needs administrator rights, and Windows asks for them.

Epson's software stays installed and works when you start it yourself. Removing Quick Document Scan offers to restore the setting.

```text
quickdocscan button status    show who receives the scan button
quickdocscan button take      let Quick Document Scan receive it
quickdocscan button give      give it back
```

Windows creates a separate device entry for each USB port, and a driver update can switch the notification back on. Quick Document Scan checks this every twenty seconds while it runs. When Windows listens again, the window shows a bar with the button "Take over the button".

What changes on your system:

- The value `Capabilities` in the driver key of the scanner, below `HKLM\SYSTEM\CurrentControlSet\Control\Class\{6BDD1FC6-810F-11D0-BEC7-08002BE2092F}`. Bit 0 says that the device reports events. Taking over the button clears it, for every entry of the scanner.
- The previous value is recorded below `HKLM\SOFTWARE\QuickDocumentScan\Button`. Giving the button back restores it and removes the record.
- The service "Windows Image Acquisition" (`stisvc`) is restarted, so that the change applies.

Nothing is uninstalled and no file of the driver is touched.

## Settings

Most settings are in the window. All of them are in `%APPDATA%\quickdocscan\config.toml`. These are the defaults:

```toml
target_dir = 'C:\Users\you\Documents\Scans'
name_pattern = "img{DD}{MM}{YYYY}_{NNNN}"
listen = "127.0.0.1:47410"
language = "auto"            # or a language code such as "en" or "de"
show_window_on_scan = true
keep_window_loaded = true    # load the window hidden at start, so that it opens at once
tray_icon = true
keep_days = 14               # days a document stays in the preview

[scan]
dpi = 300
color = "color"              # or "gray"
duplex = true
jpeg_quality = 90
page_width_mm = 210.0
page_height_mm = 297.0
deskew = true                # the scanner straightens skewed pages
back_rotate = 0              # extra rotation of back sides, in steps of 90 degrees

[pages]
drop_blank = true
blank_ink_percent = 0.15     # a page with less ink than this and no text counts as blank
auto_rotate = true           # turn each page so that its text reads upright
separator_sheet = true       # a blank sheet in the stack starts a new document
append_seconds = 0           # keep a document open for more pages: seconds, or -1 until finished

[ocr]
enabled = true
language = "de-DE"           # a language of the Windows text recognition

[device]
vendor_id = 1208             # 0x04B8
product_id = 357             # 0x0165
start_packets = ["0101"]     # button packets, as hex prefixes
stop_packets = ["0200"]
```

If the language under `[ocr]` is not installed in Windows, the text recognition uses a language of your user profile.

The log and the page spool are in `%LOCALAPPDATA%\quickdocscan`. A scanned PDF goes to the target folder; the spool only holds the pages for the preview.

## Languages

The interface comes in English and German. With the setting "Automatic" it follows the display language of Windows; any other choice under Settings → Language applies at once, without a restart. That covers the window, the messages, the menu of the notification area icon and the folder dialog.

Each language is one JSON file in [`web/lang`](web/lang). To add yours, copy `en.json`, translate the values and open a pull request. No code changes are needed, and a test checks the file. The details are in [docs/TRANSLATING.md](docs/TRANSLATING.md).

The log and the command line output are in English.

## Status

Early, and in daily use by exactly one person.

- Tested with one device: DS-410, firmware 1.11. Other ESC/I-2 scanners may work after adjusting `vendor_id`, `product_id` and the button packets, but none has been tried.
- The interface is in English and German. More languages are welcome, see [Languages](#languages).
- A Linux version is planned. The protocol code already builds there, the USB transport is missing.

## Made by

<a href="https://github.com/aiden-juice9"><img src="docs/author.jpg" alt="Profile picture of Aiden" width="96" align="left"></a>

**Aiden** wrote this because waiting for a scanner is a terrible hobby.
Found a bug, or own a scanner it should support? Open an issue.

<br clear="left">

<a href="https://juice9.org">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/juice9-logo-dark.svg">
    <img src="docs/juice9-logo.svg" alt="Juice 9 Media House" width="220">
  </picture>
</a>

Quick Document Scan is a [Juice 9](https://juice9.org) project.

## Licence

Quick Document Scan is free software under the [GNU General Public License, version 2](LICENSE).

- The gamma tables and the colour matrix in `internal/esci2/tables_ds410.go` are derived from the `epsonds` backend of the SANE project, which is published under the same licence.
- The Poppins typeface in `web/` is under the SIL Open Font License, see `web/OFL-poppins.txt`.
- The header artwork, the profile picture and the Juice 9 logo in `docs/` are not covered by the GPL. All rights to them are reserved.

## Disclaimer

This is an independent project. It is not affiliated with, endorsed by or supported by Seiko Epson Corporation. Epson, Epson Scan, ScanSmart and Document Capture Pro are trademarks of their owner. paperless-ngx is a separate open source project.
