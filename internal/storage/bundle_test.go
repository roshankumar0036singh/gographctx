package storage

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
)

func TestExportAndImportBundleRoundTrip(t *testing.T) {
	srcStore := filepath.Join(t.TempDir(), ".ggctx")
	g := graph.New()
	_, _ = g.AddNode(graph.Node{Kind: graph.KindFile, Name: "a.go", File: "a.go", StartLine: 1})
	_, _ = g.AddNode(graph.Node{Kind: graph.KindFunction, Name: "Alpha", QName: "pkg::Alpha", File: "a.go", StartLine: 3, EndLine: 6, Exported: true})

	store, err := OpenStore(srcStore, WriteOptions{Compress: true}, WALOptions{})
	if err != nil {
		t.Fatalf("OpenStore failed: %v", err)
	}
	if _, err := store.SaveSnapshot(g); err != nil {
		t.Fatalf("SaveSnapshot failed: %v", err)
	}
	_ = store.Close()

	if err := os.WriteFile(filepath.Join(srcStore, "manifest.json"), []byte(`{"version":1,"files":{}}`), 0o600); err != nil {
		t.Fatalf("WriteFile manifest failed: %v", err)
	}

	bundlePath := filepath.Join(t.TempDir(), "repo.ggctx.tar.gz")
	expMeta, err := ExportBundle(srcStore, "demo-repo", bundlePath)
	if err != nil {
		t.Fatalf("ExportBundle failed: %v", err)
	}
	if expMeta.NodeCount != 2 || !expMeta.HasManifest {
		t.Fatalf("unexpected export meta: %+v", expMeta)
	}

	dstStore := filepath.Join(t.TempDir(), ".ggctx")
	impMeta, err := ImportBundle(bundlePath, dstStore, false)
	if err != nil {
		t.Fatalf("ImportBundle failed: %v", err)
	}
	if impMeta.NodeCount != 2 || !impMeta.HasManifest {
		t.Fatalf("unexpected import meta: %+v", impMeta)
	}

	// Non-force second import should reject overwrite.
	if _, err := ImportBundle(bundlePath, dstStore, false); err == nil {
		t.Fatal("expected overwrite refusal without --force")
	}
	if _, err := ImportBundle(bundlePath, dstStore, true); err != nil {
		t.Fatalf("expected overwrite with force=true to succeed: %v", err)
	}

	loaded, _, err := ReadSnapshot(filepath.Join(dstStore, SnapshotFileName))
	if err != nil {
		t.Fatalf("ReadSnapshot imported bundle failed: %v", err)
	}
	if loaded.Stats().NodeCount != 2 {
		t.Fatalf("expected 2 nodes in imported graph, got %+v", loaded.Stats())
	}
}

func TestImportBundleRejectsPathTraversalAndSymlinks(t *testing.T) {
	writeMaliciousBundle := func(t *testing.T, hdr *tar.Header, body []byte) string {
		t.Helper()
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("WriteHeader: %v", err)
		}
		if len(body) > 0 {
			if _, err := tw.Write(body); err != nil {
				t.Fatalf("Write: %v", err)
			}
		}
		_ = tw.Close()
		_ = gz.Close()
		p := filepath.Join(t.TempDir(), "malicious.ggctx.tar.gz")
		if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		return p
	}

	cases := []struct {
		name string
		hdr  *tar.Header
		body []byte
	}{
		{
			name: "dotdot traversal",
			hdr:  &tar.Header{Name: "../index.ggctx", Mode: 0o644, Size: 4, Typeflag: tar.TypeReg},
			body: []byte("fake"),
		},
		{
			name: "absolute path",
			hdr:  &tar.Header{Name: "/tmp/index.ggctx", Mode: 0o644, Size: 4, Typeflag: tar.TypeReg},
			body: []byte("fake"),
		},
		{
			name: "backslash traversal",
			hdr:  &tar.Header{Name: `..\index.ggctx`, Mode: 0o644, Size: 4, Typeflag: tar.TypeReg},
			body: []byte("fake"),
		},
		{
			name: "symlink entry",
			hdr:  &tar.Header{Name: "index.ggctx", Linkname: "/etc/passwd", Mode: 0o777, Typeflag: tar.TypeSymlink},
		},
		{
			name: "hardlink entry",
			hdr:  &tar.Header{Name: "index.ggctx", Linkname: "/etc/passwd", Mode: 0o644, Typeflag: tar.TypeLink},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bundlePath := writeMaliciousBundle(t, tc.hdr, tc.body)
			dstStore := filepath.Join(t.TempDir(), ".ggctx")
			if _, err := ImportBundle(bundlePath, dstStore, true); err == nil {
				t.Fatalf("expected ImportBundle to reject %s", tc.name)
			}
		})
	}
}

func TestImportBundleAllowsRootDirAndSkipsUnknownEntries(t *testing.T) {
	srcStore := filepath.Join(t.TempDir(), ".ggctx")
	g := graph.New()
	_, _ = g.AddNode(graph.Node{Kind: graph.KindFile, Name: "a.go", File: "a.go", StartLine: 1})
	snapPath := filepath.Join(srcStore, SnapshotFileName)
	if err := os.MkdirAll(srcStore, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if _, err := WriteSnapshot(snapPath, g, WriteOptions{Compress: true}); err != nil {
		t.Fatalf("WriteSnapshot: %v", err)
	}
	snapBytes, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "./", Mode: 0o755, Typeflag: tar.TypeDir}); err != nil {
		t.Fatalf("WriteHeader dir: %v", err)
	}
	if err := tw.WriteHeader(&tar.Header{Name: "extra.txt", Mode: 0o644, Size: 5, Typeflag: tar.TypeReg}); err != nil {
		t.Fatalf("WriteHeader extra: %v", err)
	}
	if _, err := tw.Write([]byte("hello")); err != nil {
		t.Fatalf("Write extra: %v", err)
	}
	if err := tw.WriteHeader(&tar.Header{Name: "./" + SnapshotFileName, Mode: 0o644, Size: int64(len(snapBytes)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatalf("WriteHeader snap: %v", err)
	}
	if _, err := tw.Write(snapBytes); err != nil {
		t.Fatalf("Write snap: %v", err)
	}
	_ = tw.Close()
	_ = gz.Close()

	bundlePath := filepath.Join(t.TempDir(), "rootdir.ggctx.tar.gz")
	if err := os.WriteFile(bundlePath, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	dstStore := filepath.Join(t.TempDir(), ".ggctx")
	meta, err := ImportBundle(bundlePath, dstStore, true)
	if err != nil {
		t.Fatalf("expected ImportBundle to allow root ./ dir and skip extra.txt, got: %v", err)
	}
	if meta.NodeCount != 1 {
		t.Fatalf("expected 1 node, got %+v", meta)
	}
}

func TestImportBundleRejectsDuplicateAndOversizedEntries(t *testing.T) {
	entryCap, totalCap := maxBundleEntryBytes, maxBundleTotalBytes
	maxBundleEntryBytes, maxBundleTotalBytes = 8, 12
	t.Cleanup(func() { maxBundleEntryBytes, maxBundleTotalBytes = entryCap, totalCap })

	cases := []struct {
		name    string
		entries []string
		body    string
		want    string
	}{
		{"entry over cap", []string{SnapshotFileName}, "123456789", "invalid entry size"},
		{"total over cap", []string{"a.txt", "b.txt"}, "1234567", "uncompressed"},
		{"duplicate snapshot", []string{SnapshotFileName, "./" + SnapshotFileName}, "1234", "duplicate"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			tw := tar.NewWriter(gz)
			for _, name := range tc.entries {
				hdr := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(tc.body)), Typeflag: tar.TypeReg}
				if err := tw.WriteHeader(hdr); err != nil {
					t.Fatalf("WriteHeader: %v", err)
				}
				if _, err := tw.Write([]byte(tc.body)); err != nil {
					t.Fatalf("Write: %v", err)
				}
			}
			_ = tw.Close()
			_ = gz.Close()
			bundlePath := filepath.Join(t.TempDir(), "bad.ggctx.tar.gz")
			if err := os.WriteFile(bundlePath, buf.Bytes(), 0o600); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}

			dstStore := filepath.Join(t.TempDir(), ".ggctx")
			_, err := ImportBundle(bundlePath, dstStore, true)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q error, got %v", tc.want, err)
			}
			if _, err := os.Stat(dstStore); !os.IsNotExist(err) {
				t.Fatalf("rejected bundle must not create the store, stat: %v", err)
			}
		})
	}
}
