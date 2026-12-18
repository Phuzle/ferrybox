//go:build darwin && cgo

package sshm

/*
#include <libproc.h>
#include <string.h>
#include <sys/proc_info.h>

static int fb_bsdinfo(int pid, struct proc_bsdinfo *bi) {
	int n = proc_pidinfo(pid, PROC_PIDTBSDINFO, 0, bi, sizeof(*bi));
	return n == (int)sizeof(*bi) ? 0 : -1;
}
*/
import "C"

import (
	"fmt"
	"time"
	"unsafe"
)

// procInfo reads pid's parent, name and start time from the kernel
// (proc_pidinfo), without running anything.
func procInfo(pid int) (procStat, error) {
	if pid <= 0 {
		return procStat{}, fmt.Errorf("process %d: bad pid", pid)
	}
	var bi C.struct_proc_bsdinfo
	if C.fb_bsdinfo(C.int(pid), &bi) != 0 {
		return procStat{}, fmt.Errorf("process %d: gone or not ours", pid)
	}
	n := C.strnlen(&bi.pbi_comm[0], C.size_t(len(bi.pbi_comm)))
	name := C.GoStringN((*C.char)(unsafe.Pointer(&bi.pbi_comm[0])), C.int(n))
	start := time.Unix(int64(bi.pbi_start_tvsec), int64(bi.pbi_start_tvusec)*1000)
	return procStat{ppid: int(bi.pbi_ppid), name: name, start: start, startID: start.UnixMicro()}, nil
}
