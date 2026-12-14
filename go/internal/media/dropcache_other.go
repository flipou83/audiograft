//go:build !linux

package media

// DropCache does nothing outside Linux.
func DropCache(string) {}
