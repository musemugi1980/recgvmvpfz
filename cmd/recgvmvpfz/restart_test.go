package main

import "testing"

func TestParseTunerState(t *testing.T) {
	page := "var st =\nstate:\"0\",time:\"1\"\nvar StatusMsgIdx = 0;"
	state, inUse, ok := parseTunerState(page)
	if !ok || state != "0" || inUse != "1" {
		t.Fatalf("got (%q, %q, %v)", state, inUse, ok)
	}
	if _, _, ok := parseTunerState("<html>nothing</html>"); ok {
		t.Fatal("unexpected match on a page without st")
	}
}

func TestRadioEnableValue(t *testing.T) {
	if got := radioEnableValue("0"); got != "1" {
		t.Fatalf("state 0: got %q", got)
	}
	if got := radioEnableValue("1"); got != "0" {
		t.Fatalf("state 1: got %q", got)
	}
}

func TestTunerStatusLabel(t *testing.T) {
	cases := []struct{ state, inUse, want string }{
		{"0", "0", "有効（待機中）"},
		{"0", "1", "有効（使用中）"},
		{"1", "0", "無効"},
		{"1", "1", "無効"},
	}
	for _, c := range cases {
		if got := tunerStatusLabel(c.state, c.inUse); got != c.want {
			t.Fatalf("(%q, %q): got %q, want %q", c.state, c.inUse, got, c.want)
		}
	}
}
