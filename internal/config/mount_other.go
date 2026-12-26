//go:build !linux

package config

import "os"

// Containers with mounted secrets run Linux.
func ownedByRoot(os.FileInfo) bool  { return false }
func onReadOnlyMount(*os.File) bool { return false }
