package memwatch

import (
	"reflect"
	"testing"
)

func TestTargets(t *testing.T) {
	cmux := cmuxTarget("workspace:3")
	if got := cmux.gotoArgv(); !reflect.DeepEqual(got, []string{"cmux", "select-workspace", "--workspace", "workspace:3"}) {
		t.Fatalf("cmux goto = %q", got)
	}
	if got := cmux.sendArgv("hi"); got[0][1] != "send" || got[1][len(got[1])-1] != "enter" {
		t.Fatalf("cmux send = %q", got)
	}

	tern := ternTarget(14864881811516, 8)
	if tern.label != "tern tab 8" || tern.bin() != "tern" {
		t.Fatalf("tern target = %+v", tern)
	}
	if got := tern.gotoArgv(); !reflect.DeepEqual(got, []string{"tern", "focus", "14864881811516"}) {
		t.Fatalf("tern goto = %q", got)
	}
	want := [][]string{
		{"tern", "send", "14864881811516", "text", "hi"},
		{"tern", "send", "14864881811516", "keys", "enter"},
	}
	if got := tern.sendArgv("hi"); !reflect.DeepEqual(got, want) {
		t.Fatalf("tern send = %q", got)
	}

	for _, none := range []target{cmuxTarget(""), ternTarget(0, 1), {}} {
		if none.kind != targetNone || none.bin() != "" || none.gotoArgv() != nil || none.sendArgv("x") != nil {
			t.Fatalf("empty target must run nothing: %+v", none)
		}
	}
}
