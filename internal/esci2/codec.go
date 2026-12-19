// Package esci2 spricht das Epson-Scannerprotokoll ESC/I-2.
//
// Aufbau einer Anfrage: 12 Byte Kopf ("CMD x0000000", die Zahl ist die Länge
// des Parameterblocks in Hex), danach der Parameterblock. Die Antwort beginnt
// immer mit 64 Byte: derselbe 12-Byte-Kopf mit der Länge des folgenden
// Datenblocks, danach Einträge der Form "#XXXwert", aufgefüllt mit "#---".
package esci2

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
)

const (
	headerLen = 12
	replyLen  = 64
)

// Token ist ein Eintrag "#XXX…" aus einem Antwortblock.
type Token struct {
	Name  string
	Value []byte
}

func (t Token) String() string { return "#" + t.Name + string(t.Value) }

// Is prüft, ob der Wert mit dem Schlüsselwort beginnt.
func (t Token) Is(keyword string) bool { return bytes.HasPrefix(t.Value, []byte(keyword)) }

func buildHeader(cmd string, payloadLen int) []byte {
	return []byte(fmt.Sprintf("%-4.4sx%07x", cmd, payloadLen))
}

func parseHeader(b []byte) (cmd string, more int, err error) {
	if len(b) < headerLen {
		return "", 0, fmt.Errorf("esci2: Antwortkopf zu kurz (%d Byte)", len(b))
	}
	cmd = string(b[:4])
	if b[4] != 'x' {
		return cmd, 0, fmt.Errorf("esci2: unbekannter Längentyp %q im Kopf %q", b[4], b[:headerLen])
	}
	n, perr := strconv.ParseUint(string(b[5:12]), 16, 32)
	if perr != nil {
		return cmd, 0, fmt.Errorf("esci2: Länge im Kopf %q nicht lesbar", b[:headerLen])
	}
	return cmd, int(n), nil
}

func isHex(b []byte) bool {
	for _, c := range b {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return len(b) > 0
}

func isDec(b []byte) bool {
	for _, c := range b {
		if c < '0' || c > '9' {
			return false
		}
	}
	return len(b) > 0
}

// unitLen liefert die Länge des Wertfelds, das bei b beginnt. Felder sind
// 4 Byte (Schlüsselwort, dNNN), 8 Byte (iNNNNNNN, xNNNNNNN) oder ein
// Binärfeld mit Längenangabe (hNNN + NNN Byte).
func unitLen(b []byte) int {
	if len(b) >= 4 && b[0] == 'h' && isHex(b[1:4]) {
		n, _ := strconv.ParseUint(string(b[1:4]), 16, 32)
		return min(4+int(n), len(b))
	}
	if len(b) >= 8 && b[0] == 'i' && isDec(b[1:8]) {
		return 8
	}
	if len(b) >= 8 && b[0] == 'x' && isHex(b[1:8]) {
		return 8
	}
	n := min(4, len(b))
	// Ein Schlüsselwort endet spätestens am nächsten '#'.
	if i := bytes.IndexByte(b[:n], '#'); i >= 0 {
		return i
	}
	return n
}

// parseTokens zerlegt einen Antwortblock in seine Einträge.
func parseTokens(b []byte) []Token {
	var out []Token
	p := 0
	for p < len(b) {
		if b[p] != '#' {
			p++
			continue
		}
		if p+4 > len(b) {
			break
		}
		name := string(b[p+1 : p+4])
		p += 4
		if name == "---" {
			continue
		}
		start := p
		for p < len(b) && b[p] != '#' && b[p] != 0 {
			n := unitLen(b[p:])
			if n == 0 {
				break
			}
			p += n
		}
		out = append(out, Token{Name: name, Value: b[start:p]})
	}
	return out
}

// Units zerlegt den Wert in seine Felder.
func (t Token) Units() [][]byte {
	var out [][]byte
	b := t.Value
	for len(b) > 0 {
		n := unitLen(b)
		if n == 0 {
			break
		}
		out = append(out, b[:n])
		b = b[n:]
	}
	return out
}

// decodeInt liest ein Zahlenfeld (dNNN, iNNNNNNN, xNNNNNNN).
func decodeInt(u []byte) (int, bool) {
	switch {
	case len(u) == 4 && u[0] == 'd' && isDec(u[1:]):
		n, _ := strconv.Atoi(string(u[1:]))
		return n, true
	case len(u) == 8 && u[0] == 'i' && isDec(u[1:]):
		n, _ := strconv.Atoi(string(u[1:]))
		return n, true
	case len(u) == 8 && u[0] == 'x' && isHex(u[1:]):
		n, _ := strconv.ParseInt(string(u[1:]), 16, 64)
		return int(n), true
	}
	return 0, false
}

// Ints liefert alle Zahlenfelder des Werts in Reihenfolge.
func (t Token) Ints() []int {
	var out []int
	for _, u := range t.Units() {
		if n, ok := decodeInt(u); ok {
			out = append(out, n)
		}
	}
	return out
}

// Text liest ein Binärfeld (hNNN…) als Text ohne Leerzeichen am Ende.
func (t Token) Text() string {
	for _, u := range t.Units() {
		if len(u) >= 4 && u[0] == 'h' && isHex(u[1:4]) {
			return strings.TrimRight(string(u[4:]), " \x00")
		}
	}
	return strings.TrimRight(string(t.Value), " \x00")
}

func encodeInt(n int) string {
	if n >= 0 && n <= 999 {
		return fmt.Sprintf("d%03d", n)
	}
	return fmt.Sprintf("i%07d", n)
}
