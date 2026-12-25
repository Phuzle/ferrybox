//go:build !unix

package docker

import "time"

func alive(int) bool { return false }

func cpuTime() (time.Duration, bool) { return 0, false }

func disk(string) (size, used int64) { return 0, 0 }
