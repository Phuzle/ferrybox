//go:build !unix

package store

// The probe only runs on Linux; this keeps the package building elsewhere.
const noFollow = 0

func isLink(error) bool { return false }
