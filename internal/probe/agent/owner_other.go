//go:build !unix

package agent

import "io/fs"

func ownerOf(fs.FileInfo) string { return "" }
