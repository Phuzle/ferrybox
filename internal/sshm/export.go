package sshm

import (
	"context"
	"os/exec"
	"slices"
	"time"
)

// ValidHost checks a Host alias before it goes on an ssh command line.
func ValidHost(host string) error { return validHost(host) }

// LoginError says why an ssh that never got in failed, from its stderr:
// "host_key", "auth_failed", "unreachable" or "error".
func LoginError(stderr string) string { return classify(stderr) }

// ProcessGroup has cmd run in a process group of its own, so that what it
// starts (a ProxyCommand, a jump host's ssh) is stopped with it. Call it
// before cmd starts.
func ProcessGroup(cmd *exec.Cmd) {
	// A ProxyCommand that outlives ssh keeps its output open.
	cmd.WaitDelay = 2 * time.Second
	setProcessGroup(cmd)
}

// StopGroup ends a cmd that ProcessGroup prepared and that was started, with
// all it started: it asks first, and after 3 seconds it insists. ended is
// closed once cmd.Wait returned.
func StopGroup(cmd *exec.Cmd, ended <-chan struct{}) {
	pid := cmd.Process.Pid
	signalGroup(pid, sigTerm)
	killCmd(cmd)
	select {
	case <-ended:
		if groupAlive(pid) {
			signalGroup(pid, sigKill)
		}
	case <-time.After(3 * time.Second):
		signalGroup(pid, sigKill)
		<-ended
	}
}

// StopLeft ends what is still there of the process group of pid, after its
// first process ended by itself.
func StopLeft(pid int) {
	if groupAlive(pid) {
		signalGroup(pid, sigTerm)
	}
}

// LeftOver is a process of an earlier ferrybox, and the command line it was
// started with.
type LeftOver struct {
	PID     int
	Command string
}

// StopLeftOvers ends, with their process groups, those of procs that still
// run what they were started with, and gives back their pids.
func StopLeftOvers(ctx context.Context, procs []LeftOver) []int {
	var found []int
	for _, p := range procs {
		if sameCommand(commandOf(ctx, p.PID), p.Command) {
			signalGroup(p.PID, sigTerm)
			found = append(found, p.PID)
		}
	}
	left := slices.Clone(found)
	for deadline := time.Now().Add(3 * time.Second); len(left) > 0 && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		left = slices.DeleteFunc(left, func(pid int) bool { return !groupAlive(pid) })
	}
	for _, pid := range left {
		signalGroup(pid, sigKill)
	}
	return found
}

// NetworkState is a text that changes when this computer's network does. It
// is "" without a network.
func NetworkState() string { return networkState() }
