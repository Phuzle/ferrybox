package sshm

// ValidHost checks a Host alias before it goes on an ssh command line.
func ValidHost(host string) error { return validHost(host) }

// LoginError says why an ssh that never got in failed, from its stderr:
// "host_key", "auth_failed", "unreachable" or "error".
func LoginError(stderr string) string { return classify(stderr) }
