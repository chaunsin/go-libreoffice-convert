// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package worker

import (
	"sync/atomic"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
)

// State is the worker lifecycle state (FR-08).
type State int32

const (
	// StateIdle means the worker accepts tasks.
	StateIdle State = iota
	// StateBusy means the worker executes exactly one task.
	StateBusy
	// StateUnhealthy means the worker was drained and awaits health arbitration.
	StateUnhealthy
	// StateReconnecting means the worker rebuilds its connection (singleflight).
	StateReconnecting
	// StateRemoved means the worker is permanently out of service.
	StateRemoved
)

func (s State) String() string {
	switch s {
	case StateIdle:
		return "idle"
	case StateBusy:
		return "busy"
	case StateUnhealthy:
		return "unhealthy"
	case StateReconnecting:
		return "reconnecting"
	case StateRemoved:
		return "removed"
	}
	return "unknown"
}

// Worker binds one endpoint to one Session. Workers are created by New and
// must not be constructed directly.
type Worker struct {
	endpoint string
	pool     *Pool

	state atomic.Int32
	// Publish an immutable interface value. A custom dialer can return a
	// different concrete Session type when reconnecting.
	conn      atomic.Pointer[Session]
	failures  atomic.Int32
	connected atomic.Int64 // unix nanos of the last successful connect
	tasks     atomic.Int64 // tasks served since the last connect (recycling)
}

// Endpoint returns the worker's endpoint.
func (w *Worker) Endpoint() string { return w.endpoint }

// State returns the current lifecycle state.
func (w *Worker) State() State { return State(w.state.Load()) }

// ConnectedAt returns when the current connection was established.
func (w *Worker) ConnectedAt() time.Time {
	return time.Unix(0, w.connected.Load())
}

// Conn returns the session the worker is bound to.
func (w *Worker) Conn() Session {
	if conn := w.conn.Load(); conn != nil {
		return *conn
	}
	return nil
}

// UnoSession unwraps the production *uno.Session, reporting false when the
// pool was built with a custom Dial that is not backed by uno.
func (w *Worker) UnoSession() (*uno.Session, bool) {
	if u, ok := w.Conn().(*UnoSession); ok {
		return u.Sess, true
	}
	return nil, false
}
