package agentstree

import (
	"bytes"
	"encoding/binary"
	"strings"
	"time"
)

// anchorEnv are the variables a multiplexer sets in every process of a
// block to name that block.
var anchorEnv = []string{"TERN_PANE", "REX_BLOCK"}

// procInfo is what the kernel says about one process: its exact argv, the
// block variables (anchorEnv) of its environment and its start time. Nothing
// else of the environment is ever kept.
type procInfo struct {
	argv  []string
	panes []string // values of the anchorEnv variables that are set
	start time.Time
}

// parseProcArgs reads a kern.procargs2 buffer: argc (int32), the exec path,
// NUL padding, argc NUL-terminated arguments, then the environment strings.
// Only the anchorEnv variables are taken from the environment.
func parseProcArgs(buf []byte) (argv []string, panes []string) {
	if len(buf) < 4 {
		return nil, nil
	}
	argc := int(binary.LittleEndian.Uint32(buf[:4]))
	rest := buf[4:]
	if i := bytes.IndexByte(rest, 0); i >= 0 {
		rest = rest[i:]
	} else {
		return nil, nil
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
		panes = paneFromEnv(s, panes)
	}
	return argv, panes
}

// paneFromEnv appends kv's value to panes when kv is an anchorEnv variable.
func paneFromEnv(kv string, panes []string) []string {
	for _, name := range anchorEnv {
		if v, ok := strings.CutPrefix(kv, name+"="); ok && v != "" {
			return append(panes, v)
		}
	}
	return panes
}
