// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by an MIT-style license that can be
// found in the LICENSE file.

//go:build rmdoc_allocfail

package rmdoc

import (
	"errors"
	"path/filepath"
	"runtime"
	"testing"
)

// TestBindingAllocationFailure pins that when the C allocator fails, OpenReader and OpenReaderFile return
// ErrOutOfMemory with the failing allocation named, instead of crashing.
func TestBindingAllocationFailure(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")

	runtime.LockOSThread()

	defer runtime.UnlockOSThread()

	failAllocations()

	defer restoreAllocations()

	_, err := OpenReader([]byte("archive"), nil)

	var e *Error
	if !errors.As(err, &e) || !errors.Is(err, ErrOutOfMemory) || e.Message != "C memory for the archive" {
		t.Errorf("OpenReader = %v, want failure allocating the archive copy", err)
	}

	failAllocations()

	_, err = OpenReaderFile(missing, nil)
	if !errors.Is(err, ErrOutOfMemory) {
		t.Errorf("OpenReaderFile = %v, want failure allocating the path", err)
	}
}
