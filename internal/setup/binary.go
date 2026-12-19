package setup

// CheckResult is what CheckBinary has to say about a binary it accepts: notes
// (stdout) and warnings (stderr), one line each.
type CheckResult struct {
	Notes    []string
	Warnings []string
}

// AllowGroupWritableFlag is the setup flag that accepts group-writable
// folders; error messages name it.
const AllowGroupWritableFlag = "--allow-group-writable"
