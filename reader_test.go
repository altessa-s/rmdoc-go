// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by an MIT-style license that can be
// found in the LICENSE file.

package rmdoc_test

import (
	"archive/zip"
	"bytes"
	"errors"
	"hash/crc32"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/altessa-s/rmdoc-go"
)

// TestPackIsDeterministic pins that packing the same files twice gives identical bytes that start
// as a ZIP.
func TestPackIsDeterministic(t *testing.T) {
	a, b := packed(t), packed(t)
	if !bytes.Equal(a, b) {
		t.Fatal("the same files packed twice differ")
	}

	if !bytes.HasPrefix(a, []byte("PK\x03\x04")) {
		t.Fatal("not a ZIP")
	}
}

// TestPackRefuses pins the status Pack returns for empty input, too many files, an invalid name
// and a duplicate name.
func TestPackRefuses(t *testing.T) {
	tests := []struct {
		files []rmdoc.File
		want  rmdoc.Status
	}{
		{nil, rmdoc.StatusEmptyArchive},
		{[]rmdoc.File{}, rmdoc.StatusEmptyArchive},
		{make([]rmdoc.File, 1<<16), rmdoc.StatusArchiveTooLarge},
		{[]rmdoc.File{{Name: "a/b/c"}}, rmdoc.StatusInvalidName},
		{[]rmdoc.File{{Name: "x.rm"}, {Name: "x.rm"}}, rmdoc.StatusDuplicateName},
		// Canonically equivalent: é precomposed, and e with a combining acute.
		{[]rmdoc.File{{Name: "\u00e9.rm"}, {Name: "e\u0301.rm"}}, rmdoc.StatusDuplicateName},
	}
	for _, tt := range tests {
		_, err := rmdoc.Pack(tt.files)
		wantStatus(t, err, tt.want)
	}
}

// TestDrivePrefixedName pins that a name with a drive prefix is refused by Pack and by OpenReader.
func TestDrivePrefixedName(t *testing.T) {
	const name = "C:/data"

	t.Run("Pack", func(t *testing.T) {
		_, err := rmdoc.Pack([]rmdoc.File{{Name: name}})
		wantStatus(t, err, rmdoc.StatusInvalidName)
	})

	t.Run("OpenReader", func(t *testing.T) {
		// Pack rejects this name, so build the input with archive/zip.
		var buf bytes.Buffer

		w := zip.NewWriter(&buf)
		if _, err := w.Create(name); err != nil {
			t.Fatal(err)
		}

		if err := w.Close(); err != nil {
			t.Fatal(err)
		}

		r, err := rmdoc.OpenReader(buf.Bytes(), nil)
		if r != nil {
			defer r.Close()
		}

		wantStatus(t, err, rmdoc.StatusInvalidName)
	})
}

// TestReadBack pins that the entries of a packed archive report each file's name, method, sizes
// and CRC.
func TestReadBack(t *testing.T) {
	files := document()

	r := open(t, packed(t), nil)
	if r.Len() != len(files) {
		t.Fatalf("%d entries, want %d", r.Len(), len(files))
	}

	for i, e := range r.Entries() {
		f := files[i]
		if e.Name != f.Name || e.Method != 0 || int(e.UncompressedSize) != len(f.Data) ||
			e.CompressedSize != e.UncompressedSize || e.CRC32 != crc32.ChecksumIEEE(f.Data) {
			t.Errorf("entry %d is %+v for %q, %d bytes", i, e, f.Name, len(f.Data))
		}
	}

	ids, err := r.DocumentIDs()
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(ids, []string{"a1b2", "c3d4"}) {
		t.Fatalf("document IDs %q", ids)
	}

	got, err := r.Unpack(nil)
	if err != nil {
		t.Fatal(err)
	}

	sameFiles(t, got, files)

	if got[3].Data == nil {
		t.Errorf("an empty file unpacks as nil")
	}
}

// TestEntriesAreCopies pins that changing the slice Entries returns does not change the reader.
func TestEntriesAreCopies(t *testing.T) {
	r := open(t, packed(t), nil)
	entries := r.Entries()

	entries[0].Name = "changed"
	if r.Entries()[0].Name == "changed" {
		t.Fatal("Entries answers the reader's own slice")
	}
}

// TestOpenReaderCopiesItsInput zeroes the input after opening and pins that the reader still
// unpacks the original files.
func TestOpenReaderCopiesItsInput(t *testing.T) {
	data := packed(t)

	r := open(t, data, nil)
	for i := range data {
		data[i] = 0
	}

	got, err := r.Unpack(nil)
	if err != nil {
		t.Fatal(err)
	}

	sameFiles(t, got, document())
}

// TestUnpackSelects pins that Unpack returns only the entries the selector accepts and asks about
// every entry once.
func TestUnpackSelects(t *testing.T) {
	r := open(t, packed(t), nil)

	var seen []string

	got, err := r.Unpack(func(e rmdoc.Entry) bool {
		seen = append(seen, e.Name)
		return e.DocumentID() == "a1b2" && strings.HasSuffix(e.Name, ".rm")
	})
	if err != nil {
		t.Fatal(err)
	}

	sameFiles(t, got, document()[2:3])

	if len(seen) != r.Len() {
		t.Errorf("selection saw %d of %d entries", len(seen), r.Len())
	}

	none, err := r.Unpack(func(rmdoc.Entry) bool { return false })
	if err != nil || none == nil || len(none) != 0 {
		t.Fatalf("selecting nothing: %v, %v", none, err)
	}
}

// TestForEach pins that ForEach visits the selected entries in order with their payloads.
func TestForEach(t *testing.T) {
	r := open(t, packed(t), nil)

	var got []rmdoc.File

	err := r.ForEach(func(e rmdoc.Entry) bool { return e.Name != "a1b2.content" },
		func(e rmdoc.Entry, data []byte) error {
			got = append(got, rmdoc.File{Name: e.Name, Data: bytes.Clone(data)})
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}

	want := document()
	sameFiles(t, got, append(want[:1:1], want[2:]...))

	got = got[:0]

	if err := r.ForEach(nil, func(e rmdoc.Entry, data []byte) error {
		got = append(got, rmdoc.File{Name: e.Name, Data: bytes.Clone(data)})
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	sameFiles(t, got, document())

	wantStatus(t, r.ForEach(nil, nil), rmdoc.StatusInvalidArgument)
}

// TestForEachCanEditStoredPayload clears the payload handed to a ForEach callback and pins that a
// later Unpack still returns the original data.
func TestForEachCanEditStoredPayload(t *testing.T) {
	r := open(t, packed(t), nil)
	if err := r.ForEach(nil, func(_ rmdoc.Entry, data []byte) error {
		clear(data)
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	got, err := r.Unpack(nil)
	if err != nil {
		t.Fatal(err)
	}

	sameFiles(t, got, document())
}

// TestForEachReturnsTheCallbacksError pins that an error from the callback stops the walk and
// comes back matching both that error and ErrCallback.
func TestForEachReturnsTheCallbacksError(t *testing.T) {
	r := open(t, packed(t), nil)
	stop := errors.New("stop here")
	calls := 0

	err := r.ForEach(nil, func(rmdoc.Entry, []byte) error {
		calls++
		if calls == 2 {
			return stop
		}

		return nil
	})
	if !errors.Is(err, stop) || !errors.Is(err, rmdoc.ErrCallback) {
		t.Fatalf("got %v", err)
	}

	e := wantError(t, err, rmdoc.StatusCallback)
	if e.Name != "a1b2.content" {
		t.Errorf("the failure names %q", e.Name)
	}

	if calls != 2 {
		t.Errorf("%d calls after the failure", calls)
	}
}

// TestCallbackPanicsAreRaisedAgain pins that a panic in the select or body callback is raised
// again in the caller with its value.
func TestCallbackPanicsAreRaisedAgain(t *testing.T) {
	r := open(t, packed(t), nil)

	type marker struct{}

	for name, run := range map[string]func(){
		"select": func() { _, _ = r.Unpack(func(rmdoc.Entry) bool { panic(marker{}) }) },
		"body": func() {
			_ = r.ForEach(nil, func(rmdoc.Entry, []byte) error { panic(marker{}) })
		},
	} {
		func() {
			defer func() {
				if p := recover(); p != (marker{}) {
					t.Errorf("%s: recovered %v", name, p)
				}
			}()

			run()
			t.Errorf("%s: no panic", name)
		}()
	}
	// The reader is intact and was released by neither panic.
	if _, err := r.Unpack(nil); err != nil {
		t.Fatal(err)
	}
}

// TestChecksumMismatch corrupts the first payload and pins that ForEach fails with
// StatusChecksumMismatch, names the entry and delivers no payload.
func TestChecksumMismatch(t *testing.T) {
	data := packed(t)
	// The first payload follows its 30-byte local header and name.
	data[30+len("a1b2.metadata")] ^= 0xff
	r := open(t, data, nil)

	var seen int

	err := r.ForEach(nil, func(rmdoc.Entry, []byte) error { seen++; return nil })

	e := wantError(t, err, rmdoc.StatusChecksumMismatch)
	if e.Name != "a1b2.metadata" || seen != 0 {
		t.Fatalf("%v after %d payloads", e, seen)
	}
	// Skipped payloads are not checked.
	if _, err := r.Unpack(func(e rmdoc.Entry) bool { return e.Name != "a1b2.metadata" }); err != nil {
		t.Fatal(err)
	}
}

// TestReaderLimits pins that an archive over the entry count or entry size limit is refused, with
// the actual value and the limit in the error.
func TestReaderLimits(t *testing.T) {
	data := packed(t)
	limits := rmdoc.DefaultLimits()
	limits.MaximumEntryCount = 3
	_, err := rmdoc.OpenReader(data, &limits)

	e := wantError(t, err, rmdoc.StatusTooManyEntries)
	if e.Actual != 4 || e.Limit != 3 {
		t.Errorf("actual %d, limit %d", e.Actual, e.Limit)
	}

	limits = rmdoc.DefaultLimits()
	limits.MaximumEntrySize = 100
	r := open(t, data, &limits)
	_, err = r.Unpack(nil)
	wantStatus(t, err, rmdoc.StatusEntryTooLarge)
	// Budgets apply only to the selected payloads.
	if _, err := r.Unpack(func(e rmdoc.Entry) bool { return e.UncompressedSize <= 100 }); err != nil {
		t.Fatal(err)
	}
	// Budgets fail before any body call.
	calls := 0
	err = r.ForEach(nil, func(rmdoc.Entry, []byte) error { calls++; return nil })
	wantStatus(t, err, rmdoc.StatusEntryTooLarge)

	if calls != 0 {
		t.Errorf("%d body calls before a budget failure", calls)
	}
}

// TestNotAnArchive pins that empty, tiny and zeroed input fails with StatusNotAnArchive.
func TestNotAnArchive(t *testing.T) {
	for _, data := range [][]byte{nil, {}, []byte("PK"), bytes.Repeat([]byte{0}, 100)} {
		_, err := rmdoc.OpenReader(data, nil)
		wantStatus(t, err, rmdoc.StatusNotAnArchive)
	}
}

// TestClosedReader pins that Close can be called twice, that the entries stay readable after it,
// and that unpacking a closed reader fails.
func TestClosedReader(t *testing.T) {
	r, err := rmdoc.OpenReader(packed(t), nil)
	if err != nil {
		t.Fatal(err)
	}

	for range 2 {
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
	}

	if r.Len() != 4 || len(r.Entries()) != 4 {
		t.Errorf("the entries went with the reader")
	}

	_, err = r.Unpack(nil)
	wantStatus(t, err, rmdoc.StatusInvalidArgument)
	_, err = r.DocumentIDs()
	wantStatus(t, err, rmdoc.StatusInvalidArgument)
	wantStatus(t, r.ForEach(nil, func(rmdoc.Entry, []byte) error { return nil }),
		rmdoc.StatusInvalidArgument)
}

// Closing from inside a callback lets the walk finish; the reader goes when
// it returns.
func TestCloseInsideCallback(t *testing.T) {
	r, err := rmdoc.OpenReader(packed(t), nil)
	if err != nil {
		t.Fatal(err)
	}

	var got []rmdoc.File

	err = r.ForEach(nil, func(e rmdoc.Entry, data []byte) error {
		_ = r.Close()

		got = append(got, rmdoc.File{Name: e.Name, Data: bytes.Clone(data)})

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	sameFiles(t, got, document())

	_, err = r.Unpack(nil)
	wantStatus(t, err, rmdoc.StatusInvalidArgument)
}

// A callback may read the same reader again.
func TestNestedReads(t *testing.T) {
	r := open(t, packed(t), nil)

	err := r.ForEach(nil, func(e rmdoc.Entry, data []byte) error {
		inner, err := r.Unpack(func(x rmdoc.Entry) bool { return x.Name == e.Name })
		if err != nil {
			return err
		}

		if len(inner) != 1 || !bytes.Equal(inner[0].Data, data) {
			return errors.New("the inner read differs")
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestOpenReaderFile pins that an archive written to disk opens by path and unpacks to the same
// files.
func TestOpenReaderFile(t *testing.T) {
	dir := t.TempDir()

	path := filepath.Join(dir, "doc.rmdoc")
	if err := os.WriteFile(path, packed(t), 0o600); err != nil {
		t.Fatal(err)
	}

	r, err := rmdoc.OpenReaderFile(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	got, err := r.Unpack(nil)
	if err != nil {
		t.Fatal(err)
	}

	sameFiles(t, got, document())

	_, err = rmdoc.OpenReaderFile(filepath.Join(dir, "missing.rmdoc"), nil)

	e := wantError(t, err, rmdoc.StatusIO)
	if e.Actual != uint64(syscall.ENOENT) || e.Limit != 0 {
		t.Errorf("missing file: actual %d, limit %d, want %d and 0", e.Actual, e.Limit, uint64(syscall.ENOENT))
	}

	_, err = rmdoc.OpenReaderFile(dir, nil)
	wantStatus(t, err, rmdoc.StatusIO)
	_, err = rmdoc.OpenReaderFile("doc\x00.rmdoc", nil)
	wantStatus(t, err, rmdoc.StatusInvalidArgument)

	empty := filepath.Join(dir, "empty.rmdoc")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	_, err = rmdoc.OpenReaderFile(empty, nil)
	wantStatus(t, err, rmdoc.StatusNotAnArchive)
}

// The seeds of the C library: archives in the shapes it reads, each with a
// payload that checks out.
func TestSeedsRead(t *testing.T) {
	seeds, err := filepath.Glob(filepath.Join("testdata", "fuzz-seeds", "*"))
	if err != nil || len(seeds) == 0 {
		t.Fatalf("no seeds: %v", err)
	}

	for _, path := range seeds {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		r, err := rmdoc.OpenReader(data, nil)
		if err != nil {
			t.Errorf("%s: %v", filepath.Base(path), err)
			continue
		}

		files, err := r.Unpack(nil)
		_ = r.Close()

		if err != nil || len(files) == 0 {
			t.Errorf("%s: %d files, %v", filepath.Base(path), len(files), err)
		}
	}
}

// BenchmarkPackTooManyFiles measures how fast Pack refuses 65,536 files.
func BenchmarkPackTooManyFiles(b *testing.B) {
	files := make([]rmdoc.File, 1<<16)

	b.ReportAllocs()

	for b.Loop() {
		_, err := rmdoc.Pack(files)
		if !errors.Is(err, rmdoc.ErrArchiveTooLarge) {
			b.Fatal(err)
		}
	}
}

// BenchmarkUnpackAll measures unpacking every entry of the sample archive.
func BenchmarkUnpackAll(b *testing.B) {
	r := open(b, packed(b), nil)
	b.ReportAllocs()

	for b.Loop() {
		if _, err := r.Unpack(nil); err != nil {
			b.Fatal(err)
		}
	}
}
