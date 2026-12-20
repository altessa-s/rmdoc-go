// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by an MIT-style license that can be
// found in the LICENSE file.

//go:build rmdoc_allocfail

package rmdoc

/*
#cgo CFLAGS: -DRMDOC_TESTING
#include "rmd_internal.h"
*/
import "C"

// failAllocations makes every allocation of the vendored C library fail from now on. The failure counter belongs to the
// calling OS thread, so callers must lock the thread.
func failAllocations() { C.rmd_test_fail_after(0) }

// restoreAllocations lets the vendored C library allocate normally again on the calling OS thread.
func restoreAllocations() { C.rmd_test_fail_after(^C.size_t(0)) }
