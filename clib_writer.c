// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by an MIT-style license that can be
// found in the LICENSE file.

// Compiles the vendored rmd_writer.c into this package: cgo builds only the C
// files of the package directory itself. The digest ties the object to the
// vendored tree; see clib_digest.h.

#include "clib_digest.h"
#include "internal/clib/src/rmd_writer.c"

// The binding also validates arguments in Go. Use the writer's own state
// so a failed write and a successful finish take the same precedence.
bool rmdgo_writer_finished(const rmd_writer *w) {
    return w->finished;
}
