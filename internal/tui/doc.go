// Package tui is the terminal interface, built with Bubble Tea.
//
// Planned API:
//
//	type Options struct {
//		In    io.Reader
//		Out   io.Writer
//		Clock core.Clock
//	}
//	func Run(ctx context.Context, service *app.Service, opts Options) error
//
// It contains no rules of its own: every action goes through package app. All
// text from the server passes through core.SanitizeText before it is shown.
package tui
