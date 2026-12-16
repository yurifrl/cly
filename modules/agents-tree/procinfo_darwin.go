package agentstree

import (
	"time"

	"golang.org/x/sys/unix"
)

// readProcInfo reads argv and environment from the kern.procargs2 sysctl
// (exact argument boundaries; the kernel allows it for the user's own
// processes) and the start time from kern.proc.pid.
func readProcInfo(pid int) (procInfo, error) {
	buf, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return procInfo{}, err
	}
	var info procInfo
	info.argv, info.panes = parseProcArgs(buf)
	if k, err := unix.SysctlKinfoProc("kern.proc.pid", pid); err == nil {
		tv := k.Proc.P_starttime
		info.start = time.Unix(int64(tv.Sec), int64(tv.Usec)*1000)
	}
	return info, nil
}
