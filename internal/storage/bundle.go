package storage

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
)

const bundleMetaFileName = "bundle-meta.json"

// Decompression limits for ImportBundle. Variables so tests can lower them.
var (
	maxBundleEntryBytes int64 = 512 << 20
	maxBundleTotalBytes int64 = 1 << 30
)

// BundleMetadata describes a portable exported GoGraphCtx index bundle.
type BundleMetadata struct {
	FormatVersion int    `json:"format_version"`
	RepoName      string `json:"repo_name,omitempty"`
	IncludePrefix string `json:"include_prefix,omitempty"`
	NodeCount     int    `json:"node_count"`
	EdgeCount     int    `json:"edge_count"`
	CallSiteCount int    `json:"call_site_count"`
	HasManifest   bool   `json:"has_manifest"`
	ExportedAt    string `json:"exported_at"`
}

// BundleExportOptions configures scoped bundle export.
type BundleExportOptions struct {
	IncludePrefix string
}

// ExportBundle exports the indexed graph in storeDir (compacting any pending WAL
// frames into a canonical snapshot) alongside manifest.json into outPath as a
// gzip-compressed tar archive.
func ExportBundle(storeDir, repoName, outPath string) (BundleMetadata, error) {
	return ExportBundleWithOptions(storeDir, repoName, outPath, BundleExportOptions{})
}

// ExportBundleWithOptions exports the indexed graph, optionally scoped to files
// whose repository-relative paths match IncludePrefix.
func ExportBundleWithOptions(storeDir, repoName, outPath string, opts BundleExportOptions) (BundleMetadata, error) {
	if strings.TrimSpace(storeDir) == "" {
		return BundleMetadata{}, fmt.Errorf("storage: empty store directory")
	}
	if strings.TrimSpace(outPath) == "" {
		return BundleMetadata{}, fmt.Errorf("storage: empty bundle output path")
	}
	includePrefix, err := normalizeBundleIncludePrefix(opts.IncludePrefix)
	if err != nil {
		return BundleMetadata{}, err
	}
	snapPath := filepath.Join(storeDir, SnapshotFileName)
	if _, err := os.Stat(snapPath); err != nil {
		return BundleMetadata{}, fmt.Errorf("storage: snapshot not found at %s (run `gographctx index` first): %w", snapPath, err)
	}

	store, g, _, err := LoadStore(storeDir, WriteOptions{Compress: true}, WALOptions{}, LoadOptions{})
	if err != nil {
		return BundleMetadata{}, fmt.Errorf("storage: load store for export: %w", err)
	}
	if store != nil {
		_ = store.Close()
	}
	if includePrefix != "" {
		g, err = graphForBundlePrefix(g, includePrefix)
		if err != nil {
			return BundleMetadata{}, err
		}
	}

	tmpDir, err := os.MkdirTemp("", "ggctx-export-*")
	if err != nil {
		return BundleMetadata{}, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	tmpSnap := filepath.Join(tmpDir, SnapshotFileName)
	if _, err := WriteSnapshot(tmpSnap, g, WriteOptions{Compress: true}); err != nil {
		return BundleMetadata{}, fmt.Errorf("storage: write bundle snapshot: %w", err)
	}
	snapBytes, err := os.ReadFile(tmpSnap)
	if err != nil {
		return BundleMetadata{}, err
	}

	var manifestBytes []byte
	manifestPath := filepath.Join(storeDir, "manifest.json")
	if mb, mErr := os.ReadFile(manifestPath); mErr == nil {
		manifestBytes = mb
		if includePrefix != "" {
			manifestBytes, err = filterBundleManifest(mb, includePrefix)
			if err != nil {
				return BundleMetadata{}, err
			}
		}
	}

	st := g.Stats()
	meta := BundleMetadata{
		FormatVersion: 1,
		RepoName:      repoName,
		IncludePrefix: includePrefix,
		NodeCount:     st.NodeCount,
		EdgeCount:     st.EdgeCount,
		CallSiteCount: st.CallSiteCount,
		HasManifest:   len(manifestBytes) > 0,
		ExportedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return BundleMetadata{}, err
	}

	if parent := filepath.Dir(outPath); parent != "" && parent != "." {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return BundleMetadata{}, err
		}
	}
	tmpOut := outPath + ".tmp"
	f, err := os.OpenFile(tmpOut, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return BundleMetadata{}, err
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpOut)
		}
	}()

	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)

	writeEntry := func(name string, data []byte) error {
		hdr := &tar.Header{
			Name: name,
			Mode: 0o644,
			Size: int64(len(data)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}

	if err := writeEntry(bundleMetaFileName, metaBytes); err != nil {
		_ = tw.Close()
		_ = gz.Close()
		_ = f.Close()
		return BundleMetadata{}, err
	}
	if err := writeEntry(SnapshotFileName, snapBytes); err != nil {
		_ = tw.Close()
		_ = gz.Close()
		_ = f.Close()
		return BundleMetadata{}, err
	}
	if len(manifestBytes) > 0 {
		if err := writeEntry("manifest.json", manifestBytes); err != nil {
			_ = tw.Close()
			_ = gz.Close()
			_ = f.Close()
			return BundleMetadata{}, err
		}
	}

	if err := tw.Close(); err != nil {
		_ = gz.Close()
		_ = f.Close()
		return BundleMetadata{}, err
	}
	if err := gz.Close(); err != nil {
		_ = f.Close()
		return BundleMetadata{}, err
	}
	if err := f.Close(); err != nil {
		return BundleMetadata{}, err
	}

	if err := os.Rename(tmpOut, outPath); err != nil {
		return BundleMetadata{}, err
	}
	cleanupTmp = false
	return meta, nil
}

func normalizeBundleIncludePrefix(raw string) (string, error) {
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if trimmed == "" {
		return "", nil
	}
	if strings.HasPrefix(trimmed, "/") || isWindowsDrivePath(trimmed) {
		return "", fmt.Errorf("storage: bundle include prefix must be repository-relative: %q", raw)
	}
	for _, part := range strings.Split(trimmed, "/") {
		if part == ".." {
			return "", fmt.Errorf("storage: invalid bundle include prefix %q", raw)
		}
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("storage: invalid bundle include prefix %q", raw)
	}
	return cleaned, nil
}

func isWindowsDrivePath(value string) bool {
	if len(value) < 2 || value[1] != ':' {
		return false
	}
	return value[0] >= 'a' && value[0] <= 'z' || value[0] >= 'A' && value[0] <= 'Z'
}

func bundlePathMatchesPrefix(file, prefix string) bool {
	cleaned := path.Clean(strings.TrimPrefix(strings.ReplaceAll(file, "\\", "/"), "./"))
	return cleaned == prefix || strings.HasPrefix(cleaned, prefix+"/")
}

func graphForBundlePrefix(g *graph.Graph, prefix string) (*graph.Graph, error) {
	nodes := g.AllNodes()
	edges := g.AllEdges()
	callSites := g.GetCallSites()
	nodesByUID := make(map[graph.UID]graph.Node, len(nodes))
	included := make(map[graph.UID]bool, len(nodes))
	for _, node := range nodes {
		nodesByUID[node.UID] = node
		if bundlePathMatchesPrefix(node.File, prefix) {
			included[node.UID] = true
		}
	}
	if len(included) == 0 {
		return nil, fmt.Errorf("storage: no indexed files match bundle include prefix %q", prefix)
	}

	includedFiles := make(map[string]bool)
	for _, node := range nodes {
		if included[node.UID] {
			includedFiles[node.File] = true
		}
	}
	for _, site := range callSites {
		if bundlePathMatchesPrefix(site.File, prefix) && included[site.Caller] {
			includedFiles[site.File] = true
		}
	}

	// Keep file-independent external nodes referenced by selected files so retained
	// graph edges remain valid without pulling nodes from other source files.
	for _, edge := range edges {
		if included[edge.Source] && !included[edge.Target] {
			if node, ok := nodesByUID[edge.Target]; ok && node.File == "" {
				included[node.UID] = true
			}
		}
		if included[edge.Target] && !included[edge.Source] {
			if node, ok := nodesByUID[edge.Source]; ok && node.File == "" {
				included[node.UID] = true
			}
		}
	}

	filtered := graph.New()
	for _, node := range nodes {
		if included[node.UID] {
			if _, err := filtered.AddNode(node); err != nil {
				return nil, fmt.Errorf("storage: add scoped bundle node: %w", err)
			}
		}
	}
	for _, edge := range edges {
		if included[edge.Source] && included[edge.Target] {
			if err := filtered.AddEdge(edge); err != nil {
				return nil, fmt.Errorf("storage: add scoped bundle edge: %w", err)
			}
		}
	}
	for _, site := range callSites {
		if includedFiles[site.File] && included[site.Caller] {
			if err := filtered.AddCallSite(site); err != nil {
				return nil, fmt.Errorf("storage: add scoped bundle call site: %w", err)
			}
		}
	}
	return filtered, nil
}

func filterBundleManifest(manifest []byte, prefix string) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(manifest, &doc); err != nil {
		return nil, fmt.Errorf("storage: filter bundle manifest: %w", err)
	}
	rawFiles, ok := doc["files"]
	if !ok {
		return nil, fmt.Errorf("storage: filter bundle manifest: missing files map")
	}
	var files map[string]json.RawMessage
	if err := json.Unmarshal(rawFiles, &files); err != nil {
		return nil, fmt.Errorf("storage: filter bundle manifest files: %w", err)
	}
	filteredFiles := make(map[string]json.RawMessage)
	for file, record := range files {
		if bundlePathMatchesPrefix(file, prefix) {
			filteredFiles[file] = record
		}
	}
	filteredRaw, err := json.Marshal(filteredFiles)
	if err != nil {
		return nil, fmt.Errorf("storage: encode scoped bundle manifest: %w", err)
	}
	doc["files"] = filteredRaw
	filtered, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("storage: encode scoped bundle manifest: %w", err)
	}
	return filtered, nil
}

// ImportBundle validates a portable GoGraphCtx bundle at bundlePath and installs
// its snapshot (and manifest.json if present) into targetStoreDir.
func ImportBundle(bundlePath, targetStoreDir string, overwrite bool) (BundleMetadata, error) {
	if strings.TrimSpace(bundlePath) == "" {
		return BundleMetadata{}, fmt.Errorf("storage: empty bundle path")
	}
	if strings.TrimSpace(targetStoreDir) == "" {
		return BundleMetadata{}, fmt.Errorf("storage: empty target store directory")
	}
	targetSnap := filepath.Join(targetStoreDir, SnapshotFileName)
	if !overwrite {
		if _, err := os.Stat(targetSnap); err == nil {
			return BundleMetadata{}, fmt.Errorf("storage: index already exists at %s (pass --force to overwrite)", targetSnap)
		}
	}

	f, err := os.Open(bundlePath)
	if err != nil {
		return BundleMetadata{}, err
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return BundleMetadata{}, fmt.Errorf("storage: invalid gzip bundle %s: %w", bundlePath, err)
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	var snapBytes, manifestBytes, metaBytes []byte
	var totalBytes int64
	seen := make(map[string]bool)

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return BundleMetadata{}, fmt.Errorf("storage: read bundle tar: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			if hdr.Typeflag == tar.TypeDir {
				trimmed := strings.TrimSuffix(hdr.Name, "/")
				if trimmed == "." {
					continue
				}
				if _, vErr := validateBundleEntryName(trimmed); vErr != nil {
					return BundleMetadata{}, vErr
				}
				continue
			}
			return BundleMetadata{}, fmt.Errorf("storage: unsupported non-regular tar entry %q (type %d)", hdr.Name, hdr.Typeflag)
		}
		base, err := validateBundleEntryName(hdr.Name)
		if err != nil {
			return BundleMetadata{}, err
		}
		if hdr.Size < 0 || hdr.Size > maxBundleEntryBytes {
			return BundleMetadata{}, fmt.Errorf("storage: invalid entry size for %q", hdr.Name)
		}
		// Skipped entries are still decompressed, so they count too.
		if hdr.Size > maxBundleTotalBytes-totalBytes {
			return BundleMetadata{}, fmt.Errorf("storage: bundle exceeds %d bytes uncompressed", maxBundleTotalBytes)
		}
		totalBytes += hdr.Size
		if base != SnapshotFileName && base != "manifest.json" && base != bundleMetaFileName {
			continue
		}
		if seen[base] {
			return BundleMetadata{}, fmt.Errorf("storage: duplicate bundle entry %q", hdr.Name)
		}
		seen[base] = true
		data, err := io.ReadAll(io.LimitReader(tr, hdr.Size+1))
		if err != nil {
			return BundleMetadata{}, err
		}
		switch base {
		case SnapshotFileName:
			snapBytes = data
		case "manifest.json":
			manifestBytes = data
		case bundleMetaFileName:
			metaBytes = data
		}
	}

	if len(snapBytes) == 0 {
		return BundleMetadata{}, fmt.Errorf("storage: bundle %s missing %s", bundlePath, SnapshotFileName)
	}

	tmpDir, err := os.MkdirTemp("", "ggctx-import-*")
	if err != nil {
		return BundleMetadata{}, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	tmpSnap := filepath.Join(tmpDir, SnapshotFileName)
	if err := os.WriteFile(tmpSnap, snapBytes, 0o644); err != nil {
		return BundleMetadata{}, err
	}
	g, _, err := ReadSnapshot(tmpSnap)
	if err != nil {
		return BundleMetadata{}, fmt.Errorf("storage: bundle snapshot integrity check failed: %w", err)
	}

	var meta BundleMetadata
	if len(metaBytes) > 0 {
		_ = json.Unmarshal(metaBytes, &meta)
	}
	st := g.Stats()
	if meta.FormatVersion == 0 {
		meta.FormatVersion = 1
	}
	meta.NodeCount = st.NodeCount
	meta.EdgeCount = st.EdgeCount
	meta.CallSiteCount = st.CallSiteCount
	meta.HasManifest = len(manifestBytes) > 0

	if err := os.MkdirAll(targetStoreDir, 0o755); err != nil {
		return BundleMetadata{}, err
	}
	// Remove stale WAL so imported snapshot loads cleanly.
	_ = os.Remove(filepath.Join(targetStoreDir, WALFileName))

	if err := atomicWriteBytes(targetSnap, snapBytes); err != nil {
		return BundleMetadata{}, err
	}
	if len(manifestBytes) > 0 {
		if err := atomicWriteBytes(filepath.Join(targetStoreDir, "manifest.json"), manifestBytes); err != nil {
			return BundleMetadata{}, err
		}
	}
	return meta, nil
}

func atomicWriteBytes(dst string, data []byte) error {
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// validateBundleEntryName enforces strict top-level containment for tar entries
// inside a .ggctx.tar.gz bundle, rejecting absolute paths, backslashes, and ".." traversal.
func validateBundleEntryName(raw string) (string, error) {
	if raw == "" || strings.ContainsRune(raw, '\x00') || strings.ContainsRune(raw, '\\') {
		return "", fmt.Errorf("storage: invalid bundle entry name %q", raw)
	}
	if strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("storage: absolute bundle entry path %q", raw)
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return "", fmt.Errorf("storage: path traversal in bundle entry %q", raw)
		}
	}
	cleaned := path.Clean(raw)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.ContainsRune(cleaned, '/') {
		return "", fmt.Errorf("storage: disallowed bundle entry path %q", raw)
	}
	return cleaned, nil
}
