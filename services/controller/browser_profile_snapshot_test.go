package main

import (
	"archive/tar"
	"bytes"
	"testing"
)

func TestBrowserSnapshotDecode(t *testing.T) {
	build := func(headers ...tar.Header) []byte {
		t.Helper()
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		for _, h := range headers {
			if err := w.WriteHeader(&h); err != nil {
				t.Fatal(err)
			}
			if h.Size > 0 {
				if _, err := w.Write(bytes.Repeat([]byte("x"), int(h.Size))); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	dir := tar.Header{Name: "Default/", Typeflag: tar.TypeDir, Mode: 0700}
	file := tar.Header{Name: "Default/Preferences", Typeflag: tar.TypeReg, Mode: 0600, Size: 3}
	files, err := decodeBrowserSnapshot(build(dir, file))
	if err != nil || len(files) != 2 || !files[0].dir || string(files[1].data) != "xxx" {
		t.Fatal("valid snapshot rejected", err)
	}
	clearBrowserSnapshot(files)
	if !bytes.Equal(files[1].data, make([]byte, 3)) {
		t.Fatal("plaintext not cleared")
	}
	for _, bad := range [][]tar.Header{
		{{Name: "../escape", Typeflag: tar.TypeReg}},
		{{Name: "/escape", Typeflag: tar.TypeReg}},
		{{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "target"}},
		{{Name: "link", Typeflag: tar.TypeLink, Linkname: "target"}},
		{file},
		{dir, file, file},
		{{Name: "Default", Typeflag: tar.TypeReg}, file},
	} {
		if got, err := decodeBrowserSnapshot(build(bad...)); err == nil || got != nil {
			t.Fatal("unsafe snapshot admitted")
		}
	}
}
