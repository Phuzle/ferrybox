package apps

import (
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ErrorAnswer is every error answer of the Apps routes, of every part:
// Code is the machine word programs look at, Error always a sentence for
// people. A confirm step adds its token.
type ErrorAnswer struct {
	Code    string     `json:"code"`
	Error   string     `json:"error"`
	Confirm string     `json:"confirm,omitempty"`
	Expires *time.Time `json:"expires,omitempty"`
	// Forget: the confirm removes only ferrybox's record (the host does
	// not answer); Stays lists what stays on the host.
	Forget bool     `json:"forget,omitempty"`
	Stays  []string `json:"stays,omitempty"`
	// Registry is the registry an image needs a login for (image_login).
	Registry string `json:"registry,omitempty"`
}

// WriteError answers status with code and msg made a sentence.
func WriteError(w http.ResponseWriter, status int, code, msg string) {
	if code == "" {
		code = "failed"
	}
	WriteJSON(w, status, ErrorAnswer{Code: code, Error: Sentence(msg)})
}

// Sentence gives msg with a capital first letter and a full stop.
func Sentence(msg string) string {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return "Something went wrong."
	}
	if r, n := utf8.DecodeRuneInString(msg); unicode.IsLower(r) {
		msg = string(unicode.ToUpper(r)) + msg[n:]
	}
	switch msg[len(msg)-1] {
	case '.', '?', '!':
	default:
		msg += "."
	}
	return msg
}
