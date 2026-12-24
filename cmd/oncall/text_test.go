package main

import "testing"

func TestCheckID(t *testing.T) {
	for id, ok := range map[string]bool{
		"inc-01": true, "inc-01-1224-190000": true, "": false, "..": false, "../truth": false,
		"a/b": false, `a\b`: false, "a\x1b[2J": false, "a b": false,
	} {
		if err := checkID("run", id); (err == nil) != ok {
			t.Errorf("%q: %v", id, err)
		}
	}
}

func TestClean(t *testing.T) {
	if got := clean("a\x1b[2Jb\u202ec\nd\u0085é"); got != "a [2Jb c d é" {
		t.Fatalf("%q", got)
	}
	if got := cleanLines("one\x1b\ntwo"); got != "one \ntwo" {
		t.Fatalf("%q", got)
	}
}
