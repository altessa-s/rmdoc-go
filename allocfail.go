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

// The vendored allocator's failure counter belongs to the calling OS thread.
func failAllocations() { C.rmd_test_fail_after(0) }

func restoreAllocations() { C.rmd_test_fail_after(^C.size_t(0)) }
