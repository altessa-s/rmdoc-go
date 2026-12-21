// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by an MIT-style license that can be
// found in the LICENSE file.

package rmdoc

/*
#include <stdint.h>
#include "rmdoc/rmdoc.h"
*/
import "C"

import (
	"bytes"
	"runtime"
	"runtime/cgo"
	"sync/atomic"
)

// visit is what one ForEach or Unpack call hands its C callbacks, through a
// cgo.Handle. Caller code runs on a helper goroutine, one callback at a time.
// Fields it writes are read only after the wait, so they need no lock.
type visit struct {
	selectFn func(Entry) bool
	body     func(Entry, []byte) error

	// err is what the first failed callback failed with.
	err error
	// panicked and panicValue keep a callback's panic, recovered before it
	// can unwind through C and raised again once C has returned.
	panicked   bool
	panicValue any
	// exited keeps Goexit until the same cleanup has run.
	exited bool
	// callbacks is the goroutine the caller's functions run on, started by
	// the first callback and stopped once C has returned.
	callbacks callbackRunner
}

// liveHandles counts calls whose callback state has not yet been released.
var liveHandles atomic.Int64

// fail records the first failure of a callback.
func (v *visit) fail(err error) {
	if v.err == nil && !v.panicked && !v.exited {
		v.err = err
	}
}

// invoke keeps a callback's panic or exit until C has stopped and released
// its memory. Only the caller's code runs on the helper goroutine. Once a
// callback has ended abnormally, no other one runs.
func (v *visit) invoke(fn func()) bool {
	if v.panicked || v.exited {
		return false
	}

	result := v.callbacks.run(fn)
	v.panicked = result.panicked
	v.panicValue = result.panicValue
	// A panic(nil) under GODEBUG=panicnil=1 recovers as nil, so only the
	// runner's own flag tells it from runtime.Goexit.
	v.exited = !result.returned && !result.panicked

	return result.returned
}

// raise panics again with a panic a callback recovered from, now that no C
// frame is left between it and the caller.
func (v *visit) raise() {
	if v.panicked {
		panic(v.panicValue)
	}
	if v.exited {
		runtime.Goexit()
	}
}

// run calls C with a handle to v, deleting the handle afterwards and raising
// any panic or exit of a callback.
func (v *visit) run(call func(handle C.uintptr_t) C.rmd_status) C.rmd_status {
	if v.body == nil && v.selectFn == nil {
		return call(0)
	}

	liveHandles.Add(1)
	h := cgo.NewHandle(v)
	status := call(C.uintptr_t(h))
	h.Delete()
	v.callbacks.stop()
	liveHandles.Add(-1)
	v.raise()
	return status
}

// callbackError answers the error a callback failure becomes: an *Error of
// StatusCallback that unwraps to what the callback failed with.
func (v *visit) callbackError(status C.rmd_status, cerr *C.rmd_error) error {
	if status == C.RMD_OK {
		return nil
	}
	e := cError(status, cerr)
	if e.Status == StatusCallback {
		e.Err = v.err
	}
	return e
}

// rmdgoSelect answers 1 to include an entry, 0 to skip it and -1 to stop.
//
//export rmdgoSelect
func rmdgoSelect(handle C.uintptr_t, entry *C.rmd_entry) (answer C.int) {
	v := cgo.Handle(handle).Value().(*visit)
	e, err := entryFromC(entry)
	if err != nil {
		v.fail(err)
		return -1
	}
	var selected bool
	if !v.invoke(func() { selected = v.selectFn(e) }) {
		return -1
	}
	if selected {
		return 1
	}
	return 0
}

// rmdgoBody answers 0 to go on and -1 to stop.
//
//export rmdgoBody
func rmdgoBody(handle C.uintptr_t, entry *C.rmd_entry, data *C.uint8_t, size C.size_t) (answer C.int) {
	v := cgo.Handle(handle).Value().(*visit)
	e, err := entryFromC(entry)
	if err != nil {
		v.fail(err)
		return -1
	}
	payload, err := borrowedBytes(data, size)
	if err != nil {
		v.fail(err)
		return -1
	}

	// Stored bytes belong to the reader and may point into a read-only mapping.
	if e.Method == C.RMD_STORE {
		payload = bytes.Clone(payload)
	}

	if !v.invoke(func() { err = v.body(e, payload) }) {
		return -1
	}
	if err != nil {
		v.fail(err)
		return -1
	}
	return 0
}

// callbackRunner reuses one goroutine for a call's select and body callbacks.
// Waiting for each answer keeps caller code synchronous without allowing it
// to unwind a C frame. An abnormal answer ends the worker as well.
type callbackRunner struct {
	// jobs carries each callback to the runner's goroutine; closing it ends
	// the goroutine.
	jobs chan func()
	// answers carries back how each callback ended.
	answers chan callbackResult
	// stopped is closed once the runner's goroutine has finished.
	stopped chan struct{}
}

// callbackResult is how one callback ended: whether it returned, whether it panicked, and the
// value it panicked with.
type callbackResult struct {
	// returned is true when the callback returned normally.
	returned bool
	// panicked is true when it panicked, even with a nil value under
	// GODEBUG=panicnil=1. Neither flag set means runtime.Goexit.
	panicked bool
	// panicValue is what it panicked with.
	panicValue any
}

// run runs fn on the runner's goroutine, starting it on first use, and returns how fn ended.
func (r *callbackRunner) run(fn func()) callbackResult {
	if r.jobs == nil {
		r.jobs = make(chan func())
		r.answers = make(chan callbackResult)

		r.stopped = make(chan struct{})
		go func() {
			defer close(r.stopped)

			var failure callbackResult

			finished := false
			defer func() {
				if !finished {
					r.answers <- failure
				}
			}()

			func() {
				defer func() { failure.panicValue = recover() }()

				for fn := range r.jobs {
					fn()
					fn = nil //nolint:ineffassign // Release borrowed captures before answering.

					r.answers <- callbackResult{returned: true}
				}

				finished = true
			}()
			// Recovery resumes here even for panic(nil). Goexit skips this line.
			failure.panicked = !finished
		}()
	}

	r.jobs <- fn

	return <-r.answers
}

// stop ends the runner's goroutine and waits for it to finish.
func (r *callbackRunner) stop() {
	if r.jobs != nil {
		close(r.jobs)
		<-r.stopped
	}
}
