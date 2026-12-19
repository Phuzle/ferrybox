//go:build !unix

package setup

// TempDirs is unused off unix.
var TempDirs []string

// CheckBinary: ferrybox's service runs on macOS and Linux only.
func CheckBinary(path string, allowGroupWritable bool) (CheckResult, error) {
	return CheckResult{}, ErrUnsupported
}
