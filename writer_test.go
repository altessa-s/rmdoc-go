// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by an MIT-style license that can be
// found in the LICENSE file.

package rmdoc_test

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/altessa-s/rmdoc-go"
)

// create answers a writer of a staging file in a temporary directory, closed
// when the test ends, and the file's path.
func create(t *testing.T, compression rmdoc.Compression, layout rmdoc.Layout) (*rmdoc.Writer, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "out.rmdoc")

	w, err := rmdoc.CreateWriter(path, compression, layout)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = w.Close() })

	return w, path
}

// readFile opens the archive at path with OpenReaderFile and fails the test on an error.
func readFile(t *testing.T, path string) *rmdoc.Reader {
	t.Helper()

	r, err := rmdoc.OpenReaderFile(path, nil)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = r.Close() })

	return r
}

// TestWriterRoundTrip adds files with each compression choice, finishes the archive and pins that
// the reader returns the same files.
func TestWriterRoundTrip(t *testing.T) {
	files := document()
	w, path := create(t, rmdoc.CompressionDeflate, rmdoc.LayoutDevice)

	compressions := []rmdoc.Compression{
		rmdoc.CompressionDefault, rmdoc.CompressionStore, rmdoc.CompressionDefault, rmdoc.CompressionDeflate,
	}
	for i, f := range files {
		if err := w.Add(f, compressions[i]); err != nil {
			t.Fatal(err)
		}
	}

	if err := w.Finish(); err != nil {
		t.Fatal(err)
	}

	r := readFile(t, path)
	entries := r.Entries()
	// The page is long and regular: the writer's deflate keeps it. The
	// stored entry stays stored, and the empty file cannot shrink.
	if entries[2].Method != 8 || entries[2].CompressedSize >= entries[2].UncompressedSize {
		t.Errorf("the page is %+v", entries[2])
	}

	if entries[1].Method != 0 || entries[3].Method != 0 {
		t.Errorf("methods %d and %d, want stored", entries[1].Method, entries[3].Method)
	}

	got, err := r.Unpack(nil)
	if err != nil {
		t.Fatal(err)
	}

	sameFiles(t, got, files)
}

// TestUTF8NameFlag pins that a non-ASCII name sets the UTF-8 flag in both the local and the
// central header.
func TestUTF8NameFlag(t *testing.T) {
	files := []rmdoc.File{{Name: "café.rm", Data: []byte("ink")}}
	check := func(t *testing.T, data []byte) {
		t.Helper()

		z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}

		if len(z.File) != 1 {
			t.Fatalf("got %d ZIP entries, want 1", len(z.File))
		}

		// archive/zip exposes central directory flags. Check the local header too.
		const utf8Flag = 1 << 11

		if !bytes.HasPrefix(data, []byte("PK\x03\x04")) || len(data) < 8 {
			t.Fatal("missing local file header")
		}

		if flags := binary.LittleEndian.Uint16(data[6:8]); flags&utf8Flag == 0 {
			t.Errorf("local flags %#x lack the UTF-8 bit", flags)
		}

		if flags := z.File[0].Flags; flags&utf8Flag == 0 {
			t.Errorf("central flags %#x lack the UTF-8 bit", flags)
		}

		got, err := open(t, data, nil).Unpack(nil)
		if err != nil {
			t.Fatal(err)
		}

		sameFiles(t, got, files)
	}

	t.Run("Pack", func(t *testing.T) {
		data, err := rmdoc.Pack(files)
		if err != nil {
			t.Fatal(err)
		}

		check(t, data)
	})

	t.Run("Writer", func(t *testing.T) {
		w, path := create(t, rmdoc.CompressionStore, rmdoc.LayoutDevice)
		if err := w.Add(files[0], rmdoc.CompressionDefault); err != nil {
			t.Fatal(err)
		}

		if err := w.Finish(); err != nil {
			t.Fatal(err)
		}

		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		check(t, data)
	})
}

// TestWriterRefusesOwnOutput pins that AddFile refuses the writer's own output file.
func TestWriterRefusesOwnOutput(t *testing.T) {
	w, path := create(t, rmdoc.CompressionStore, rmdoc.LayoutDevice)
	wantStatus(t, w.AddFile("page.rm", path), rmdoc.StatusInvalidArgument)
}

// TestWriterAddFile adds a file larger than one chunk from disk and pins that it reads back intact
// and that a missing file fails with StatusIO.
func TestWriterAddFile(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "page.rm")

	data := bytes.Repeat([]byte{1, 2, 3, 4, 5}, 300_000) // past one chunk
	if err := os.WriteFile(source, data, 0o600); err != nil {
		t.Fatal(err)
	}

	w, path := create(t, rmdoc.CompressionDeflate, rmdoc.LayoutDevice)
	if err := w.AddFile("a1b2/p1.rm", source); err != nil {
		t.Fatal(err)
	}

	wantStatus(t, w.AddFile("a1b2/p2.rm", filepath.Join(dir, "missing")), rmdoc.StatusIO)
	wantStatus(t, w.AddFile("a1b2/p2.rm", "x\x00"), rmdoc.StatusInvalidArgument)

	if err := w.Finish(); err != nil {
		t.Fatalf("finish after a missing source: %v", err)
	}

	r := readFile(t, path)
	if e := r.Entries()[0]; e.Method != 0 {
		t.Errorf("a file source is %+v, want stored", e)
	}

	got, err := r.Unpack(nil)
	if err != nil {
		t.Fatal(err)
	}

	sameFiles(t, got, []rmdoc.File{{Name: "a1b2/p1.rm", Data: data}})
}

// TestWriterRecoversFromRefusedNames pins that a refused add leaves the writer usable, and that
// finishing an empty writer fails.
func TestWriterRecoversFromRefusedNames(t *testing.T) {
	w, path := create(t, rmdoc.CompressionStore, rmdoc.LayoutDevice)
	wantStatus(t, w.Finish(), rmdoc.StatusEmptyArchive)
	wantStatus(t, w.Add(rmdoc.File{Name: "a/b/c"}, rmdoc.CompressionDefault), rmdoc.StatusInvalidName)
	wantStatus(t, w.Add(rmdoc.File{Name: "a"}, rmdoc.Compression(3)), rmdoc.StatusInvalidArgument)

	if err := w.Add(rmdoc.File{Name: "a", Data: []byte("x")}, rmdoc.CompressionDefault); err != nil {
		t.Fatal(err)
	}

	wantStatus(t, w.Add(rmdoc.File{Name: "a"}, rmdoc.CompressionDefault), rmdoc.StatusDuplicateName)

	if err := w.Finish(); err != nil {
		t.Fatal(err)
	}

	wantStatus(t, w.Finish(), rmdoc.StatusArchiveFinished)
	wantStatus(t, w.Add(rmdoc.File{Name: "b"}, rmdoc.CompressionDefault), rmdoc.StatusArchiveFinished)

	if r := readFile(t, path); r.Len() != 1 {
		t.Fatalf("%d entries", r.Len())
	}
}

// TestPackageLayout pins that the package layout accepts nested names and that the reader, which
// takes the device layout only, refuses such an archive.
func TestPackageLayout(t *testing.T) {
	w, path := create(t, rmdoc.CompressionDeflate, rmdoc.LayoutPackage)
	if err := w.Add(rmdoc.File{Name: "META-INF/container.xml", Data: []byte("<x/>")}, rmdoc.CompressionDefault); err != nil {
		t.Fatal(err)
	}

	if err := w.Add(rmdoc.File{Name: "OEBPS/text/ch1.xhtml", Data: []byte("<p/>")}, rmdoc.CompressionDefault); err != nil {
		t.Fatal(err)
	}

	if err := w.Finish(); err != nil {
		t.Fatal(err)
	}
	// A reader takes the device layout only.
	_, err := rmdoc.OpenReaderFile(path, nil)
	wantStatus(t, err, rmdoc.StatusInvalidName)
}

// TestCreateWriterRefuses pins the status CreateWriter returns for a default compression, an
// unknown layout, a missing directory and a path with a NUL.
func TestCreateWriterRefuses(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.rmdoc")
	_, err := rmdoc.CreateWriter(path, rmdoc.CompressionDefault, rmdoc.LayoutDevice)
	wantStatus(t, err, rmdoc.StatusInvalidArgument)
	_, err = rmdoc.CreateWriter(path, rmdoc.CompressionStore, rmdoc.Layout(5))
	wantStatus(t, err, rmdoc.StatusInvalidArgument)
	_, err = rmdoc.CreateWriter(filepath.Join(dir, "no", "such", "dir.rmdoc"), rmdoc.CompressionStore, rmdoc.LayoutDevice)
	wantStatus(t, err, rmdoc.StatusIO)
	_, err = rmdoc.CreateWriter("out\x00.rmdoc", rmdoc.CompressionStore, rmdoc.LayoutDevice)
	wantStatus(t, err, rmdoc.StatusInvalidArgument)
}

// TestClosedWriter pins that Close can be called twice and that every later call fails with
// StatusInvalidArgument.
func TestClosedWriter(t *testing.T) {
	w, _ := create(t, rmdoc.CompressionStore, rmdoc.LayoutDevice)
	for range 2 {
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	}

	wantStatus(t, w.Add(rmdoc.File{Name: "a"}, rmdoc.CompressionDefault), rmdoc.StatusInvalidArgument)
	wantStatus(t, w.AddFile("a", "b"), rmdoc.StatusInvalidArgument)
	wantStatus(t, w.Finish(), rmdoc.StatusInvalidArgument)
}

// The writer's deflated output and Pack's stored output hold the same files.
func TestWriterAgreesWithPack(t *testing.T) {
	w, path := create(t, rmdoc.CompressionDeflate, rmdoc.LayoutDevice)
	for _, f := range document() {
		if err := w.Add(f, rmdoc.CompressionDefault); err != nil {
			t.Fatal(err)
		}
	}

	if err := w.Finish(); err != nil {
		t.Fatal(err)
	}

	written, err := readFile(t, path).Unpack(nil)
	if err != nil {
		t.Fatal(err)
	}

	inMemory, err := open(t, packed(t), nil).Unpack(nil)
	if err != nil {
		t.Fatal(err)
	}

	sameFiles(t, written, inMemory)
}

// TestFinishedWriterArgumentErrors pins that a finished writer reports StatusArchiveFinished even
// for bad arguments.
func TestFinishedWriterArgumentErrors(t *testing.T) {
	w, _ := create(t, rmdoc.CompressionStore, rmdoc.LayoutDevice)
	if err := w.Add(rmdoc.File{Name: "a"}, rmdoc.CompressionDefault); err != nil {
		t.Fatal(err)
	}

	if err := w.Finish(); err != nil {
		t.Fatal(err)
	}

	t.Run("compression", func(t *testing.T) {
		wantStatus(t, w.Add(rmdoc.File{Name: "b"}, rmdoc.Compression(3)), rmdoc.StatusArchiveFinished)
	})
	t.Run("source path", func(t *testing.T) {
		wantStatus(t, w.AddFile("b", "bad\x00path"), rmdoc.StatusArchiveFinished)
	})
}
