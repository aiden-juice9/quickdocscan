# Translating Quick Document Scan

Every text the program shows comes from one JSON file per language in [`web/lang`](../web/lang). Adding a language means adding one file. No Go or JavaScript changes are needed.

## Add a language

1. Copy `web/lang/en.json` to `web/lang/<code>.json`.
   `<code>` is the BCP 47 code of your language, written like `fr`, `pt-BR` or `zh-Hant`.
2. Translate the values. Leave the keys as they are.
3. Set `language.name` to the name of the language in the language itself, for example `Français`. This is the name shown in the settings.
4. Run the test (see below).
5. Open a pull request that contains the new file.

The language appears in the settings as soon as the file exists. With the setting `Automatic`, the program picks it for users whose Windows display language matches the code.

## Improve a translation

Edit the values in the existing file, run the test and open a pull request.

`en.json` is the source. A new text is added there first, then to the other files.

## Rules

**Keys.** A file holds the same keys as `en.json`: none missing, none extra. The order of the keys and blank lines between groups do not matter.

**Placeholders.** A word in braces, such as `{name}`, is replaced by a value when the text is shown. Keep every placeholder of the English text, spelled exactly the same. You may move it to another place in the sentence.

```json
"error.name.exists": "A file {name}.pdf already exists"
"error.name.exists": "Eine Datei {name}.pdf gibt es schon"
```

**Plural forms.** Texts that depend on a count come as a group of keys with the endings `.one` and `.other` in English. `{n}` is the number.

```json
"doc.pages.one": "{n} page",
"doc.pages.other": "{n} pages"
```

Provide the endings your language uses for whole numbers, out of `zero`, `one`, `two`, `few`, `many` and `other`. These are the plural categories of the Unicode CLDR. `other` is always required. Polish, for example, needs `one`, `few`, `many` and `other`; Japanese needs only `other`. A form may leave out `{n}`.

**Plain text.** The values are plain text. HTML is shown as written, not interpreted.

**Names.** The program name “Quick Document Scan” is not translated. The same goes for names of settings in `config.toml` that appear in error texts, such as `target_dir`.

**Length.** Labels of buttons and of the left rail have little room. Keep them about as long as the English text.

**Tone.** Short and factual. No exclamation marks.

**File format.** UTF-8, one flat JSON object, every value a string. Write quotation marks inside a text as typographic quotes (`“…”`) or escape them as `\"`. A backslash is written `\\`.

## Run the test

With [Go](https://go.dev/dl/) installed, run this in the repository folder:

```bash
go test ./internal/i18n/
```

The test reads every file in `web/lang` and reports:

- invalid JSON, duplicate keys and values that are not strings,
- keys that are missing or that `en.json` does not have,
- plural forms that are missing or that the language does not use,
- placeholders that differ from the English text,
- an empty `language.name`.

The maintainer runs the same test before a pull request is merged.

## Try it in the program

Build and start the program with the simulated scanner. No hardware is needed.

```bash
bash build.sh
bin/quickdocscan -sim
```

This opens the window and starts the service with the simulated scanner, unless a service is already running. Choose your language under Settings → Language. The change applies at once.

## For developers: adding a text

1. Add the key and the English text to `web/lang/en.json`, and the translation to the other files.
2. Use the key:
   - in `web/index.html` with the attribute `data-i18n="key"` for the text of an element, or `data-i18n-title`, `data-i18n-aria-label`, `data-i18n-placeholder`, `data-i18n-alt` for an attribute,
   - in `web/app.js` with `t("key", { name: value })`, or `tn("key", count)` for a plural group,
   - in Go with `i18n.M("key", "name", value)` for a text and `i18n.E(...)` for an error, or `T` and `N` on a bundle.
3. Write the key as a string literal directly in the call. The test finds used keys by these calls and attributes. It fails for a key that is not in `en.json` and for a key in `en.json` that nothing uses.

Keys are segments of letters and digits joined by dots, grouped by the part of the interface: `settings.language`, `doc.delete.confirm`.

Log lines and command line output are not translated.
