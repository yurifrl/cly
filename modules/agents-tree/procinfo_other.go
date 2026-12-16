//go:build !darwin

package agentstree

import (
	"bytes"
	"os"
	"strconv"
)

// readProcInfo reads argv and the block variables from /proc (Linux). The start time
// is left unknown, which turns the claude stale-file check off.
func readProcInfo(pid int) (procInfo, error) {
	dir := "/proc/" + strconv.Itoa(pid) + "/"
	cmdline, err := os.ReadFile(dir + "cmdline")
	if err != nil {
		return procInfo{}, err
	}
	var info procInfo
	for _, a := range bytes.Split(bytes.TrimRight(cmdline, "\x00"), []byte{0}) {
		info.argv = append(info.argv, string(a))
	}
	if env, err := os.ReadFile(dir + "environ"); err == nil {
		for _, kv := range bytes.Split(env, []byte{0}) {
			info.panes = paneFromEnv(string(kv), info.panes)
		}
	}
	return info, nil
}
