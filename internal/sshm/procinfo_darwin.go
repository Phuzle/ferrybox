//go:build darwin && cgo

package sshm

/*
#include <errno.h>
#include <libproc.h>
#include <mach/mach_time.h>
#include <string.h>
#include <sys/proc_info.h>
#include <sys/resource.h>

// fb_bsdinfo returns 0, or the errno of proc_pidinfo (-1: a short answer).
static int fb_bsdinfo(int pid, struct proc_bsdinfo *bi) {
	errno = 0;
	int n = proc_pidinfo(pid, PROC_PIDTBSDINFO, 0, bi, sizeof(*bi));
	if (n <= 0) {
		return errno ? errno : ESRCH;
	}
	return n == (int)sizeof(*bi) ? 0 : -1;
}

// fb_started_ago sets *ago to how long ago pid started, in nanoseconds of
// mach_absolute_time (the clock Go's monotonic time uses on macOS, which a
// wall-clock change does not move). It returns 0 or an errno.
static int fb_started_ago(int pid, unsigned long long *ago) {
	struct rusage_info_v2 ri;
	errno = 0;
	if (proc_pid_rusage(pid, RUSAGE_INFO_V2, (rusage_info_t *)&ri) != 0) {
		return errno ? errno : ESRCH;
	}
	uint64_t now = mach_absolute_time();
	mach_timebase_info_data_t tb;
	if (mach_timebase_info(&tb) != KERN_SUCCESS || tb.denom == 0) {
		return EINVAL;
	}
	uint64_t d = now > ri.ri_proc_start_abstime ? now - ri.ri_proc_start_abstime : 0;
	*ago = d / tb.denom * tb.numer + d % tb.denom * tb.numer / tb.denom;
	return 0;
}
*/
import "C"

import (
	"fmt"
	"syscall"
	"time"
	"unsafe"
)

// procInfo reads pid's parent, name and start from the kernel, without
// running anything. Errors wrap the errno (syscall.ESRCH: no such process,
// syscall.EPERM: not ours to read).
func procInfo(pid int) (procStat, error) {
	if pid <= 0 {
		return procStat{}, fmt.Errorf("process %d: bad pid", pid)
	}
	var bi C.struct_proc_bsdinfo
	switch rc := C.fb_bsdinfo(C.int(pid), &bi); {
	case rc == -1:
		return procStat{}, fmt.Errorf("process %d: short proc_pidinfo answer", pid)
	case rc != 0:
		return procStat{}, fmt.Errorf("process %d: proc_pidinfo: %w", pid, syscall.Errno(rc))
	}
	var ago C.ulonglong
	if rc := C.fb_started_ago(C.int(pid), &ago); rc != 0 {
		return procStat{}, fmt.Errorf("process %d: proc_pid_rusage: %w", pid, syscall.Errno(rc))
	}
	// start is on Go's monotonic clock (now minus the age), so comparing it
	// with another time.Now is immune to wall-clock jumps.
	start := time.Now().Add(-time.Duration(ago))
	n := C.strnlen(&bi.pbi_comm[0], C.size_t(len(bi.pbi_comm)))
	name := C.GoStringN((*C.char)(unsafe.Pointer(&bi.pbi_comm[0])), C.int(n))
	// The stamp is the kernel's recorded start (wall clock, µs): the same
	// for a process every time it is read.
	stamp := int64(bi.pbi_start_tvsec)*1_000_000 + int64(bi.pbi_start_tvusec)
	return procStat{ppid: int(bi.pbi_ppid), name: name, start: start, startID: stamp}, nil
}
