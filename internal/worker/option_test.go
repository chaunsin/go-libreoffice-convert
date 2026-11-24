// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package worker

import (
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
