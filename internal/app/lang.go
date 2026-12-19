package app

import (
	"strings"

	"quickdocscan/internal/esci2"
	"quickdocscan/internal/i18n"
)

// Lang returns the effective language: the one from the settings or, with
// "auto", the display language of the operating system. The page, the
// window and the notification area icon all use this value.
func (a *App) Lang() string { return a.texts.Resolve(a.Config().Language) }

// Languages lists the languages the user can choose from.
func (a *App) Languages() []i18n.Language { return a.texts.Languages() }

// T translates a key into the effective language. kv are pairs of
// placeholder name and value.
func (a *App) T(key string, kv ...any) string { return a.texts.T(a.Lang(), key, kv...) }

// localize sets Error of each document to its text in the language lang
// and clears ErrMsg.
func (a *App) localize(docs []Doc, lang string) []Doc {
	for i := range docs {
		if m := docs[i].ErrMsg; m != nil {
			docs[i].Error, docs[i].ErrMsg = a.texts.Text(lang, *m), nil
		}
	}
	return docs
}

// deviceCauses maps the error causes reported by the device to their texts.
var deviceCauses = map[string]i18n.Msg{
	"PE":   i18n.M("device.error.pe"),
	"PJ":   i18n.M("device.error.pj"),
	"OPN":  i18n.M("device.error.opn"),
	"DFED": i18n.M("device.error.dfed"),
	"DTCL": i18n.M("device.error.dtcl"),
	"LOCK": i18n.M("device.error.lock"),
	"ERR":  i18n.M("device.error.err"),
}

// deviceMsg returns the text for an error reported by the device.
func deviceMsg(e *esci2.DeviceError) i18n.Msg {
	cause, ok := deviceCauses[strings.ToUpper(e.Cause)]
	if !ok {
		cause = i18n.M("device.error.unknown", "code", e.Cause)
	}
	return i18n.M("device.error", "cause", cause, "part", e.Part)
}
