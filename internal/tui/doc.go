// Package tui is the interactive interface: a full-screen one built with Bubble
// Tea, and a plain one of questions and answers for screen readers.
//
// It holds no rules of its own: every action goes through package app. All text
// from a server passes through core.SanitizeText before it is shown.
package tui
