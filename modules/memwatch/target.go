package memwatch

import (
	"fmt"
	"strconv"
)

// targetKind says which multiplexer a row's target lives in.
type targetKind int

const (
	targetNone targetKind = iota
	targetCmux            // id is a cmux workspace ref, e.g. "workspace:3"
	targetTern            // id is a Tern block id
)

// target is where the switch and send actions of a row go.
type target struct {
	kind  targetKind
	id    string
	label string // shown in the list and detail views
}

func cmuxTarget(ref string) target {
	if ref == "" {
		return target{}
	}
	return target{kind: targetCmux, id: ref, label: ref}
}

func ternTarget(block int64, tab int) target {
	if block == 0 {
		return target{}
	}
	return target{kind: targetTern, id: strconv.FormatInt(block, 10), label: fmt.Sprintf("tern tab %d", tab)}
}

// bin is the command the target's actions run; "" for no target.
func (t target) bin() string {
	switch t.kind {
	case targetCmux:
		return "cmux"
	case targetTern:
		return "tern"
	}
	return ""
}

// gotoArgv is the command that shows the target.
func (t target) gotoArgv() []string {
	switch t.kind {
	case targetCmux:
		return []string{"cmux", "select-workspace", "--workspace", t.id}
	case targetTern:
		return []string{"tern", "focus", t.id}
	}
	return nil
}

// sendArgv are the commands that type text into the target and press Enter.
func (t target) sendArgv(text string) [][]string {
	switch t.kind {
	case targetCmux:
		return [][]string{
			{"cmux", "send", "--workspace", t.id, text},
			{"cmux", "send-key", "--workspace", t.id, "enter"},
		}
	case targetTern:
		return [][]string{
			{"tern", "send", t.id, "text", text},
			{"tern", "send", t.id, "keys", "enter"},
		}
	}
	return nil
}
