//go:build unix && !(darwin && cgo)

package fsperm

import "os"

// Linux has no macOS-style extended ACLs; a POSIX ACL shows in the mode's
// group bits, which PrivateDir already clears. A macOS build without cgo
// cannot read ACLs (and already refuses the secret store's default).
func hasACL(*os.File) (bool, error) { return false, nil }

func stripACL(*os.File) error { return nil }
