package tui

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/anbarsaleem/passerby/internal/app"
	"github.com/anbarsaleem/passerby/internal/config"
	"github.com/anbarsaleem/passerby/internal/core"
)

// explain turns an error into a sentence or two for someone who does not know
// how passerby works.
func explain(err error) string {
	if unsure, ok := errors.AsType[*app.UnsureError](err); ok {
		return sentence(core.SanitizeTextLimit(unsure.Brief, maxResultText))
	}
	if staysBehind(err) {
		return sentence(core.SanitizeTextLimit(err.Error(), maxResultText)) // Who and where.
	}
	text := core.SanitizeTextLimit(err.Error(), maxErrorText)
	if leavesToken(err) || leavesCode(err) {
		return sentence(text) // Says what to do, so nothing may be left out.
	}
	_, unhealthy := errors.AsType[app.HealthError](err)
	switch {
	case unhealthy:
		return sentence(text)
	case errors.Is(err, app.ErrWrongPassword):
		return "The user name or the password is wrong. Type both again."
	case errors.Is(err, app.ErrQuickConnectExpired):
		return "The Quick Connect code expired before it was approved. Choose Quick Connect again for a new one."
	case errors.Is(err, core.ErrNotAdmin):
		return "This account is not a Jellyfin administrator, and only an administrator can manage users. Sign in with another account."
	case errors.Is(err, app.ErrQuickConnectOff):
		return "Quick Connect is turned off on this server. Choose another way to sign in."
	case errors.Is(err, app.ErrServerExists):
		return "You already have a saved server with this name. Type another name."
	case errors.Is(err, app.ErrSetupUnfinished):
		return "This Jellyfin server is new and its own setup is not finished. Open its address in a browser, finish the setup there, then try again."
	case errors.Is(err, core.ErrServerMismatch):
		return "This address now leads to another Jellyfin server than the one you saved, so your sign-in was not sent. " +
			"If you installed the server anew, remove it with \"passerby server remove\" and add it again."
	case errors.Is(err, config.ErrNoCredential):
		return "There is no saved sign-in for this server."
	case errors.Is(err, core.ErrUnauthorized):
		return "The server no longer accepts the saved sign-in."
	case errors.Is(err, context.DeadlineExceeded):
		return "The server did not answer in time. Check that it is running and that the address is right."
	case errors.Is(err, core.ErrInsecureURL):
		return "Plain HTTP (http://) is only possible on your own network, and this address is not on it. Use the server's https:// address."
	case errors.Is(err, core.ErrUnavailable):
		// What comes before it is about passerby's own steps.
		if i := strings.LastIndex(text, core.ErrUnavailable.Error()); i >= 0 {
			text = text[i:]
		}
		return sentence(text) + " Check that it is running and that the address is right."
	}
	return sentence(text)
}

// needsSignIn is true if only signing in again helps.
func needsSignIn(err error) bool {
	return errors.Is(err, config.ErrNoCredential) || errors.Is(err, core.ErrUnauthorized) || errors.Is(err, core.ErrNotAdmin)
}

func sentence(text string) string {
	first, size := utf8.DecodeRuneInString(text)
	if size == 0 {
		return "Something went wrong."
	}
	text = string(unicode.ToUpper(first)) + text[size:]
	if !strings.ContainsAny(text[len(text)-1:], ".!?") {
		text += "."
	}
	return text
}
