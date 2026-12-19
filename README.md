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

## Build and run

```bash
bash build.sh
```

This writes two programs to `bin/`: `quickdocscan.exe` (no console window) and `quickdocscanc.exe` (with console, for diagnostics).

```text
quickdocscan              open the window (starts the service if needed)
quickdocscan run          run the service in the background
quickdocscan run -sim     the same, with the simulated scanner
quickdocscanc probe       query the device and show button packets
quickdocscan install      start with Windows, add a Start menu entry
quickdocscan uninstall    remove both again
```

### Freeing the scanner button

As long as Epson's own software listens for the button, it will start as well. Epson Event Manager registers itself as the handler for the scanner's device events. To hand the button over, either uninstall Epson Event Manager and Document Capture Pro, or switch off the event capability of the device in the registry. `quickdocscan install` does not do this for you yet.

## Settings

Most settings are in the window. All of them are in `%APPDATA%\quickdocscan\config.toml`:

```toml
target_dir = 'D:\Scans'
name_pattern = "img{DD}{MM}{YYYY}_{NNNN}"
listen = "127.0.0.1:47410"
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
separator_sheet = false
```

The log and the page spool are in `%LOCALAPPDATA%\quickdocscan`.

## Status

Early, and in daily use by exactly one person.

- Tested with one device: DS-410, firmware 1.11. Other ESC/I-2 scanners may work after adjusting `vendor_id`, `product_id` and the button packets, but none has been tried.
- The interface is in German.
- A Linux version is planned. The protocol code already builds there, the USB transport is missing.

## Licence

Not chosen yet. The gamma tables and the colour matrix in `internal/esci2/tables_ds410.go` are derived from the `epsonds` backend of the SANE project, which is published under the GPL. The licence of this project will have to be compatible with that.

The Poppins typeface in `web/` is under the SIL Open Font License, see `web/OFL-poppins.txt`.

## Disclaimer

This is an independent project. It is not affiliated with, endorsed by or supported by Seiko Epson Corporation. Epson and Document Capture Pro are trademarks of their owner.
