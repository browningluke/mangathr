package main

import "testing"

func TestSetLogLevelRejectsUnknown(t *testing.T) {
	if err := setLogLevel("verbose"); err == nil {
		t.Fatal("want error")
	}
	if err := setLogLevel("OFF"); err != nil {
		t.Fatal(err)
	}
}
