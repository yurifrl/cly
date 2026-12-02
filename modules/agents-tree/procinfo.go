package agentstree

import (
	"bytes"
	"encoding/binary"
	"strconv"
	"strings"
	"time"
)

// procInfo is what the kernel says about one process: its exact argv, the
// TERN_PANE of its environment and its start time. Nothing else of the
// environment is ever kept.
type procInfo struct {
	argv  []string
	pane  int64
	start time.Time
}

// parseProcArgs reads a kern.procargs2 buffer: argc (int32), the exec path,
// NUL padding, argc NUL-terminated arguments, then the environment strings.
// Only TERN_PANE is taken from the environment.
func parseProcArgs(buf []byte) (argv []string, pane int64) {
	if len(buf) < 4 {
		return nil, 0
	}
	argc := int(binary.LittleEndian.Uint32(buf[:4]))
	rest := buf[4:]
	if i := bytes.IndexByte(rest, 0); i >= 0 {
		rest = rest[i:]
	} else {
		return nil, 0
	}
	rest = bytes.TrimLeft(rest, "\x00")
	next := func() (string, bool) {
		if len(rest) == 0 {
			return "", false
		}
		i := bytes.IndexByte(rest, 0)
		if i < 0 {
			s := string(rest)
			rest = nil
			return s, true
		}
		s := string(rest[:i])
		rest = rest[i+1:]
		return s, true
	}
	for len(argv) < argc {
		s, ok := next()
		if !ok {
			break
		}
		argv = append(argv, s)
	}
	for {
		s, ok := next()
		if !ok || s == "" {
			break
		}
		pane = paneFromEnv(s, pane)
	}
	return argv, pane
}

// paneFromEnv returns TERN_PANE's value when kv is that variable, else cur.
func paneFromEnv(kv string, cur int64) int64 {
	if v, ok := strings.CutPrefix(kv, "TERN_PANE="); ok {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	return cur
}
