package main

import "testing"

func TestGroupName(t *testing.T) {
	for env, want := range map[string]string{
		"":                   defaultGroupName,
		"  ":                 defaultGroupName,
		"acme.example.com":   "acme.example.com",
		" acme.example.com ": "acme.example.com",
	} {
		t.Setenv("GROUP_NAME", env)
		if got := groupName(); got != want {
			t.Errorf("GROUP_NAME=%q: groupName() = %q, want %q", env, got, want)
		}
	}
}
