package main

import "testing"

func TestPermitted(t *testing.T) {
	for expression, want := range map[string]bool{
		"MIT":                   true,
		"(MPL-2.0 OR MIT)":      true,
		"MIT AND BSD-3-Clause":  true,
		"MIT AND GPL-3.0":       false,
		"MPL-2.0":               false,
		"(MIT OR X) AND Zlib":   false,
		"SEE LICENSE IN readme": false,
		"":                      false,
	} {
		if got := permitted(expression); got != want {
			t.Errorf("permitted(%q) = %v, want %v", expression, got, want)
		}
	}
}

func TestLicenseText(t *testing.T) {
	mit := "Permission is hereby granted,\nfree of charge, to any person"
	if got := identify(mit); got != "MIT" {
		t.Errorf("identify = %q, want MIT", got)
	}
	gpl := "GNU LESSER GENERAL PUBLIC LICENSE\n   Version 3"
	if identify(gpl) != "" || forbidden(gpl) == "" {
		t.Error("LGPL text was accepted")
	}
	if forbidden(mit) != "" {
		t.Error("MIT text was refused")
	}
}
