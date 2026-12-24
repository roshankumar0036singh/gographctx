package storage

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
)

func FuzzDecodeSnapshot(f *testing.F) {
	dir := f.TempDir()
	g := graph.New()
	_, _ = g.AddNode(graph.Node{Kind: graph.KindFile, Name: "a.go", File: "a.go", StartLine: 1})
	_, _ = g.AddNode(graph.Node{Kind: graph.KindFunction, Name: "Run", QName: "pkg::Run", File: "a.go", StartLine: 3, EndLine: 5})

	for _, compress := range []bool{false, true} {
		snapPath := filepath.Join(dir, "seed.ggctx")
		if _, err := WriteSnapshot(snapPath, g, WriteOptions{Compress: compress}); err == nil {
			if raw, rErr := os.ReadFile(snapPath); rErr == nil {
				f.Add(raw)
			}
		}
	}

	// Corrupt magic bytes, truncated header, and oversized counts.
	f.Add([]byte("BADMAGIC\x00\x01"))
	f.Add([]byte("GGCTX\x00\x00\x01\xff\xff\xff\xff"))
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = UnmarshalSnapshotHeader(data)
		snapPath := filepath.Join(t.TempDir(), "fuzz.ggctx")
		if err := os.WriteFile(snapPath, data, 0o644); err == nil {
			_, _, _ = ReadSnapshot(snapPath)
		}
	})
}

func FuzzReplayWAL(f *testing.F) {
	storeDir := filepath.Join(f.TempDir(), ".ggctx")
	store, err := OpenStore(storeDir, WriteOptions{Compress: false}, WALOptions{})
	if err == nil {
		_, _ = store.AppendReplaceFile("b.go", []graph.Node{
			{Kind: graph.KindFile, Name: "b.go", File: "b.go", StartLine: 1},
		}, nil, nil)
		_ = store.Close()
		if raw, rErr := os.ReadFile(filepath.Join(storeDir, WALFileName)); rErr == nil {
			f.Add(raw)
		}
	}

	// Corrupt magic bytes, truncated frame, oversized length.
	f.Add([]byte("BADWAL\x00\x01"))
	f.Add([]byte("GGCWAL\x00\x01\xff\xff\xff\x7f"))
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = UnmarshalWALHeader(data)
		walPath := filepath.Join(t.TempDir(), "fuzz.wal")
		if err := os.WriteFile(walPath, data, 0o644); err == nil {
			_, _ = ReplayWAL(walPath, graph.New(), true)
			_, _ = ReplayWAL(walPath, graph.New(), false)
		}
	})
}

func FuzzImportBundle(f *testing.F) {
	// Seed with a valid exported bundle.
	srcStore := filepath.Join(f.TempDir(), ".ggctx")
	g := graph.New()
	_, _ = g.AddNode(graph.Node{Kind: graph.KindFile, Name: "a.go", File: "a.go", StartLine: 1})
	if store, err := OpenStore(srcStore, WriteOptions{Compress: true}, WALOptions{}); err == nil {
		_, _ = store.SaveSnapshot(g)
		_ = store.Close()
		bundlePath := filepath.Join(f.TempDir(), "valid.ggctx.tar.gz")
		if _, err := ExportBundle(srcStore, "seed", bundlePath); err == nil {
			if raw, rErr := os.ReadFile(bundlePath); rErr == nil {
				f.Add(raw)
			}
		}
	}

	// Seed with tar-slip and symlink payloads.
	makeTarGz := func(hdr *tar.Header, body []byte) []byte {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		_ = tw.WriteHeader(hdr)
		if len(body) > 0 {
			_, _ = tw.Write(body)
		}
		_ = tw.Close()
		_ = gz.Close()
		return buf.Bytes()
	}
	f.Add(makeTarGz(&tar.Header{Name: "../index.ggctx", Mode: 0o644, Size: 4, Typeflag: tar.TypeReg}, []byte("evil")))
	f.Add(makeTarGz(&tar.Header{Name: "index.ggctx", Linkname: "/etc/passwd", Mode: 0o777, Typeflag: tar.TypeSymlink}, nil))
	f.Add([]byte("not-gzip-data"))

	f.Fuzz(func(t *testing.T, data []byte) {
		tmp := t.TempDir()
		bundlePath := filepath.Join(tmp, "fuzz.ggctx.tar.gz")
		if err := os.WriteFile(bundlePath, data, 0o644); err != nil {
			return
		}
		dstStore := filepath.Join(tmp, "store", ".ggctx")
		_, _ = ImportBundle(bundlePath, dstStore, true)
	})
}
