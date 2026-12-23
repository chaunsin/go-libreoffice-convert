// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"
)

func TestParseOptionMapEmpty(t *testing.T) {
	for _, spec := range []string{"", "   "} {
		m, err := parseOptionMap(spec)
		if err != nil || len(m) != 0 {
			t.Fatalf("parseOptionMap(%q) = %v, %v; want empty map, nil", spec, m, err)
		}
	}
}

func TestParseOptionMapTypes(t *testing.T) {
	m, err := parseOptionMap(`{"PageRange":"1-3","Quality":90,"Big":3000000000,"Ratio":0.5,"Tagged":true}`)
	if err != nil {
		t.Fatalf("parseOptionMap: %v", err)
	}

	if m["PageRange"] != "1-3" {
		t.Errorf("PageRange = %#v, want string", m["PageRange"])
	}

	if m["Quality"] != int32(90) {
		t.Errorf("Quality = %#v, want int32(90)", m["Quality"])
	}

	if m["Big"] != int64(3000000000) {
		t.Errorf("Big = %#v, want int64(3000000000)", m["Big"])
	}

	if m["Ratio"] != float64(0.5) {
		t.Errorf("Ratio = %#v, want float64(0.5)", m["Ratio"])
	}

	if m["Tagged"] != true {
		t.Errorf("Tagged = %#v, want true", m["Tagged"])
	}
}

func TestParseOptionMapRejects(t *testing.T) {
	for _, spec := range []string{
		`{"Nested":{"a":1}}`,
		`{"Arr":[1,2]}`,
		`{"Null":null}`,
		`null`,
		`{"Quality":90} trailing`,
		`{"Quality":90}{"Extra":1}`,
		`[1,2]`,
		`not json`,
		`{"Huge":99999999999999999999999999}`,
	} {
		if _, err := parseOptionMap(spec); err == nil {
			t.Errorf("parseOptionMap(%q) succeeded, want error", spec)
		}
	}
}
