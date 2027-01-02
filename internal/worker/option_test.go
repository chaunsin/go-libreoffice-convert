// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package worker

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestValidateEndpoints(t *testing.T) {
	if _, err := ValidateEndpoints(nil); err == nil {
		t.Fatal("empty endpoints accepted")
	}

	if _, err := ValidateEndpoints([]string{"  "}); err == nil {
		t.Fatal("blank endpoint accepted")
	}

	if _, err := ValidateEndpoints([]string{"nohost"}); err == nil {
		t.Fatal("host without port accepted")
	}

	if _, err := ValidateEndpoints([]string{"h:70000"}); err == nil {
		t.Fatal("out-of-range port accepted")
	}

	if _, err := ValidateEndpoints([]string{"a:1", "a:1"}); err == nil {
		t.Fatal("duplicate endpoints accepted")
	}

	got, err := ValidateEndpoints([]string{" 127.0.0.1:2002 ", "[::1]:2003"})
	if err != nil {
		t.Fatalf("valid endpoints rejected: %v", err)
	}

	if got[0] != "127.0.0.1:2002" || got[1] != "[::1]:2003" {
		t.Fatalf("normalized endpoints = %v", got)
	}
}

func TestValidateEndpointsDuplicateNormalization(t *testing.T) {
	cases := []struct {
		name            string
		endpoints       []string
		wantErr         bool
		wantErrContains string
	}{
		{
			name:            "service name and numeric port are duplicates",
			endpoints:       []string{"127.0.0.1:http", "127.0.0.1:80"},
			wantErr:         true,
			wantErrContains: "duplicate",
		},
		{
			name:      "case-different hostnames are duplicates",
			endpoints: []string{"Example.COM:2002", "example.com:2002"},
			wantErr:   true,
		},
		{
			name:      "expanded and compressed IPv6 are duplicates",
			endpoints: []string{"[0:0:0:0:0:0:0:1]:2002", "[::1]:2002"},
			wantErr:   true,
		},
		{
			name:      "IPv4-mapped IPv6 and IPv4 are duplicates",
			endpoints: []string{"[::ffff:127.0.0.1]:2002", "127.0.0.1:2002"},
			wantErr:   true,
		},
		{
			name:      "distinct ports are accepted",
			endpoints: []string{"127.0.0.1:80", "127.0.0.1:443"},
		},
		{
			name:      "distinct hosts are accepted",
			endpoints: []string{"a.example.com:2002", "b.example.com:2002"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ValidateEndpoints(tc.endpoints)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ValidateEndpoints(%v) = %v, want duplicate error", tc.endpoints, got)
				}

				if tc.wantErrContains != "" && !strings.Contains(err.Error(), tc.wantErrContains) {
					t.Fatalf("ValidateEndpoints(%v) error = %q, want it to contain %q", tc.endpoints, err, tc.wantErrContains)
				}
				return
			}

			if err != nil {
				t.Fatalf("ValidateEndpoints(%v): %v", tc.endpoints, err)
			}

			if len(got) != len(tc.endpoints) {
				t.Fatalf("got %v, want %v", got, tc.endpoints)
			}

			for i := range got {
				if got[i] != tc.endpoints[i] {
					t.Fatalf("endpoint %d = %q, want original %q", i, got[i], tc.endpoints[i])
				}
			}
		})
	}
}

func TestValidateEndpointsPipeCase(t *testing.T) {
	cases := []struct {
		name      string
		endpoints []string
		wantDup   bool
	}{
		{
			name:      "identical pipe names are duplicates",
			endpoints: []string{"pipe://LOPipe", "pipe://LOPipe"},
			wantDup:   true,
		},
		{
			name:      "case-different pipe names collide only on Windows",
			endpoints: []string{"pipe://LOPipe", "pipe://lopipe"},
			wantDup:   runtime.GOOS == "windows",
		},
		{
			name:      "case-different pipe names with whitespace are duplicates on Windows",
			endpoints: []string{" pipe://LOPipe ", "pipe://lopipe"},
			wantDup:   runtime.GOOS == "windows",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ValidateEndpoints(tc.endpoints)
			if tc.wantDup {
				if err == nil || !strings.Contains(err.Error(), "duplicate endpoint") {
					t.Fatalf("ValidateEndpoints(%v) = %v, %v, want duplicate error", tc.endpoints, got, err)
				}
				return
			}

			if err != nil {
				t.Fatalf("ValidateEndpoints(%v): %v", tc.endpoints, err)
			}

			trimmed := []string{strings.TrimSpace(tc.endpoints[0]), strings.TrimSpace(tc.endpoints[1])}
			for i := range got {
				if got[i] != trimmed[i] {
					t.Fatalf("pipe spelling not preserved: got %q, want %q", got[i], trimmed[i])
				}
			}
		})
	}
}

func TestReconnectPolicyValidation(t *testing.T) {
	cases := []ReconnectPolicy{
		{MaxAttempts: -1, InitialInterval: time.Millisecond, BackoffFactor: 1, MaxInterval: time.Millisecond, TotalWindow: time.Second},
		{MaxAttempts: 0, InitialInterval: time.Millisecond, BackoffFactor: 1, MaxInterval: time.Millisecond, TotalWindow: time.Second},
		{MaxAttempts: 1, InitialInterval: 0, BackoffFactor: 1, MaxInterval: time.Millisecond, TotalWindow: time.Second},
		{MaxAttempts: 1, InitialInterval: time.Millisecond, BackoffFactor: 0.5, MaxInterval: time.Millisecond, TotalWindow: time.Second},
		{MaxAttempts: 1, InitialInterval: 2 * time.Millisecond, BackoffFactor: 1, MaxInterval: time.Millisecond, TotalWindow: time.Second},
		{MaxAttempts: 1, InitialInterval: time.Millisecond, BackoffFactor: 1, MaxInterval: time.Millisecond, TotalWindow: 0},
	}
	for i, policy := range cases {
		cfg := testConfig()

		cfg.ReconnectPolicy = policy
		if err := cfg.validate(); err == nil {
			t.Errorf("case %d: invalid policy accepted", i)
		}
	}
}

func TestWithProcessReady(t *testing.T) {
	cfg := testConfig()
	if cfg.ProcessReady != nil {
		t.Fatal("ProcessReady is non-nil by default, want nil")
	}

	ready := func(context.Context, string) error { return nil }
	WithProcessReady(ready)(&cfg)

	if cfg.ProcessReady == nil {
		t.Fatal("WithProcessReady did not set Config.ProcessReady")
	}

	if err := cfg.ProcessReady(context.Background(), "127.0.0.1:1"); err != nil {
		t.Fatalf("ProcessReady hook returned %v, want nil", err)
	}

	WithProcessReady(nil)(&cfg)

	if cfg.ProcessReady != nil {
		t.Fatal("WithProcessReady(nil) did not clear Config.ProcessReady")
	}
}

func testConfig() Config {
	return Config{
		HealthCheckInterval: 20 * time.Millisecond,
		HealthCheckTimeout:  50 * time.Millisecond,
		HealthCheckFailures: 3,
		ReconnectPolicy: ReconnectPolicy{
			MaxAttempts:     2,
			InitialInterval: 5 * time.Millisecond,
			BackoffFactor:   2,
			MaxInterval:     20 * time.Millisecond,
			TotalWindow:     2 * time.Second,
		},
		DialTimeout: time.Second,
		Logger:      discardLogger(),
		Dial:        dialer(&fakeSession{}),
	}
}
