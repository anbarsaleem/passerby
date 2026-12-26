// Package core holds the types and interfaces shared by the rest of passerby.
//
// It does no I/O and depends only on the standard library, so any package may
// import it. Packages that talk to a server, a disk or a terminal accept the
// interfaces defined here and return the sentinel errors defined here.
package core
