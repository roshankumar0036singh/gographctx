package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/roshankumar0036singh/gographctx/internal/config"
	"github.com/roshankumar0036singh/gographctx/internal/storage"
)

type cleanReport struct {
	StoreDir     string   `json:"store_dir"`
	Existed      bool     `json:"existed"`
	RemovedFiles []string `json:"removed_files"`
	RemovedDir   bool     `json:"removed_dir"`
}

type doctorConfigStatus struct {
	Path         string `json:"path"`
	Exists       bool   `json:"exists"`
	Valid        bool   `json:"valid"`
	Error        string `json:"error,omitempty"`
	DataDir      string `json:"data_dir"`
	IgnoreFile   string `json:"ignore_file"`
	UseGitignore bool   `json:"use_gitignore"`
}

type doctorIgnoreStatus struct {
	GGctxIgnorePath   string `json:"ggctxignore_path"`
	GGctxIgnoreExists bool   `json:"ggctxignore_exists"`
	GitignorePath     string `json:"gitignore_path"`
	GitignoreExists   bool   `json:"gitignore_exists"`
	UseGitignore      bool   `json:"use_gitignore"`
	Valid             bool   `json:"valid"`
	Error             string `json:"error,omitempty"`
}

type doctorSnapshotStatus struct {
	StoreDir         string `json:"store_dir"`
	Path             string `json:"path"`
	Exists           bool   `json:"exists"`
	Valid            bool   `json:"valid"`
	Error            string `json:"error,omitempty"`
	FormatVersion    uint32 `json:"format_version,omitempty"`
	NodeCount        int    `json:"node_count,omitempty"`
	EdgeCount        int    `json:"edge_count,omitempty"`
	WALFramesApplied int    `json:"wal_frames_applied,omitempty"`
}

type doctorReport struct {
	Version      string               `json:"version"`
	IndexVersion uint32               `json:"index_version"`
	RepoRoot     string               `json:"repo_root"`
	Healthy      bool                 `json:"healthy"`
	Config       doctorConfigStatus   `json:"config"`
	Ignore       doctorIgnoreStatus   `json:"ignore"`
	Snapshot     doctorSnapshotStatus `json:"snapshot"`
	MCPConfig    map[string]any       `json:"mcp_config"`
}

var cleanArtifactNames = map[string]bool{
	storage.SnapshotFileName:          true,
	storage.SnapshotFileName + ".tmp": true, // interrupted atomic snapshot write
	storage.WALFileName:               true,
	storage.WALFileName + ".tmp":      true, // interrupted atomic WAL write
	"wal.log":                         true, // legacy WAL filename retained for cleanup
	"manifest.json":                   true,
	"manifest.json.tmp":               true, // interrupted atomic manifest write
}

func isCleanArtifactName(name string) bool {
	return cleanArtifactNames[name] || strings.HasPrefix(name, ".ggctx-tmp-")
}

func isProtectedCleanPath(absRoot, storeDir string) (bool, string) {
	canonicalPath := func(p string) string {
		clean := filepath.Clean(p)
		if resolved, err := filepath.EvalSymlinks(clean); err == nil {
			return filepath.Clean(resolved)
		}
		return clean
	}
	isSameOrUnder := func(target, base string) bool {
		rel, err := filepath.Rel(base, target)
		if err != nil {
			return false
		}
		return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
	}
	canonStore := canonicalPath(storeDir)
	canonRoot := canonicalPath(absRoot)
	if canonStore == canonRoot {
		return true, "repository root"
	}
	gitEntry := filepath.Join(canonRoot, ".git")
	if gi, err := os.Stat(gitEntry); err == nil {
		if gi.IsDir() {
			if isSameOrUnder(canonStore, canonicalPath(gitEntry)) {
				return true, "Git administrative directory"
			}
		} else {
			if raw, rerr := os.ReadFile(gitEntry); rerr == nil {
				for _, line := range strings.Split(string(raw), "\n") {
					if strings.HasPrefix(strings.TrimSpace(line), "gitdir:") {
						gd := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "gitdir:"))
						if !filepath.IsAbs(gd) {
							gd = filepath.Join(canonRoot, gd)
						}
						canonGD := canonicalPath(gd)
						if isSameOrUnder(canonStore, canonGD) {
							return true, "Git worktree metadata directory"
						}
						// Check commondir parent for linked worktrees as well.
						if cdRaw, cdErr := os.ReadFile(filepath.Join(canonGD, "commondir")); cdErr == nil {
							cd := strings.TrimSpace(string(cdRaw))
							if cd != "" {
								if !filepath.IsAbs(cd) {
									cd = filepath.Join(canonGD, cd)
								}
								if isSameOrUnder(canonStore, canonicalPath(cd)) {
									return true, "Git common administrative directory"
								}
							}
						}
					}
				}
			}
		}
	}
	return false, ""
}

func parseRepoCommandFlags(name string, args []string, errOut io.Writer, extra ...func(*flag.FlagSet)) (commonFlags, string, string, int) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(errOut)
	var cf commonFlags
	registerCommonFlags(fs, &cf, "text")
	for _, register := range extra {
		register(fs)
	}
	reordered := reorderFlagsBeforeArgs(args, map[string]bool{
		"config":  true,
		"workers": true,
		"format":  true,
	})
	if err := fs.Parse(reordered); err != nil {
		return cf, "", "", 2
	}
	normFmt, err := validateFormat(cf.format)
	if err != nil {
		_, _ = fmt.Fprintln(errOut, err)
		return cf, "", "", 2
	}
	target := "."
	if fs.NArg() > 0 {
		target = fs.Arg(0)
	}
	absRoot, err := filepath.Abs(target)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "resolve path: %v\n", err)
		return cf, "", "", 1
	}
	info, err := os.Stat(absRoot)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "target path %s: %v\n", absRoot, err)
		return cf, "", "", 1
	}
	if !info.IsDir() {
		_, _ = fmt.Fprintf(errOut, "target path %s is not a directory\n", absRoot)
		return cf, "", "", 1
	}
	return cf, normFmt, absRoot, 0
}

func runClean(args []string, out io.Writer, errOut io.Writer) int {
	var compact bool
	cf, normFmt, absRoot, code := parseRepoCommandFlags("clean", args, errOut, func(fs *flag.FlagSet) {
		fs.BoolVar(&compact, "compact", false, "fold the WAL into the snapshot instead of removing the index")
	})
	if code != 0 {
		return code
	}
	cfg, err := loadRepoConfig(absRoot, cf)
	if err != nil {
		if cf.force && strings.TrimSpace(cf.configPath) == "" {
			if !cf.quiet {
				_, _ = fmt.Fprintf(errOut, "warning: load config failed (%v); falling back to default store dir (--force)\n", err)
			}
			cfg = config.DefaultConfig()
		} else {
			_, _ = fmt.Fprintf(errOut, "load config: %v\n", err)
			return 1
		}
	}

	storeDir := resolveStoreDir(absRoot, cfg)
	if compact {
		return runCheckpoint(storeDir, cfg, normFmt, cf.quiet, out, errOut)
	}
	report := cleanReport{
		StoreDir:     storeDir,
		RemovedFiles: []string{},
	}

	info, statErr := os.Stat(storeDir)
	if errors.Is(statErr, os.ErrNotExist) {
		return writeCleanReport(out, normFmt, cf.quiet, report)
	}
	if statErr != nil {
		_, _ = fmt.Fprintf(errOut, "stat store dir %s: %v\n", storeDir, statErr)
		return 1
	}
	if !info.IsDir() {
		_, _ = fmt.Fprintf(errOut, "store path %s is not a directory\n", storeDir)
		return 1
	}
	if protected, reason := isProtectedCleanPath(absRoot, storeDir); protected {
		_, _ = fmt.Fprintf(errOut, "refusing to clean %s: resolves to %s\n", storeDir, reason)
		return 1
	}
	report.Existed = true

	entries, err := os.ReadDir(storeDir)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "read store dir %s: %v\n", storeDir, err)
		return 1
	}

	var toRemove []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !isCleanArtifactName(name) {
			_, _ = fmt.Fprintf(errOut, "refusing to clean %s: unexpected non-index entry %q\n", storeDir, name)
			return 1
		}
		toRemove = append(toRemove, name)
	}
	slices.Sort(toRemove)

	for _, name := range toRemove {
		full := filepath.Join(storeDir, name)
		if err := os.Remove(full); err != nil {
			_, _ = fmt.Fprintf(errOut, "remove %s: %v\n", full, err)
			return 1
		}
		report.RemovedFiles = append(report.RemovedFiles, name)
	}

	if err := os.Remove(storeDir); err != nil {
		_, _ = fmt.Fprintf(errOut, "remove empty store dir %s: %v\n", storeDir, err)
		return 1
	}
	report.RemovedDir = true

	return writeCleanReport(out, normFmt, cf.quiet, report)
}

type checkpointReport struct {
	StoreDir       string `json:"store_dir"`
	FramesFolded   int    `json:"wal_frames_folded"`
	WALBytesBefore int64  `json:"wal_bytes_before"`
	WALBytesAfter  int64  `json:"wal_bytes_after"`
}

// runCheckpoint loads the snapshot and WAL and rewrites them as a single snapshot.
// It takes no lock, so no `watch` process may be writing to the same store.
func runCheckpoint(storeDir string, cfg config.Config, format string, quiet bool, out, errOut io.Writer) int {
	snapPath := filepath.Join(storeDir, storage.SnapshotFileName)
	if _, err := os.Stat(snapPath); err != nil {
		_, _ = fmt.Fprintf(errOut, "no index to compact at %s: %v\n", snapPath, err)
		return 1
	}
	report := checkpointReport{StoreDir: storeDir}
	walPath := filepath.Join(storeDir, storage.WALFileName)
	if info, err := os.Stat(walPath); err == nil {
		report.WALBytesBefore = info.Size()
	}

	store, g, stats, err := storage.LoadStore(
		storeDir,
		storage.WriteOptions{Compress: cfg.CompressSnapshots, Sync: cfg.SyncWrites},
		storage.WALOptions{Sync: cfg.SyncWrites, CompactThresholdBytes: cfg.WALCompactThresholdBytes},
		storage.LoadOptions{AllowTrailingPartialWAL: true},
	)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "load index failed: %v\n", err)
		return 1
	}
	_, err = store.Compact(g)
	if closeErr := store.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "compact failed: %v\n", err)
		return 1
	}
	report.FramesFolded = stats.WALFramesApplied
	if info, err := os.Stat(walPath); err == nil {
		report.WALBytesAfter = info.Size()
	}

	if format == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else if !quiet {
		_, _ = fmt.Fprintf(out, "Compacted %s: folded %d WAL frames (%d -> %d bytes)\n",
			storeDir, report.FramesFolded, report.WALBytesBefore, report.WALBytesAfter)
	}
	return 0
}

func writeCleanReport(out io.Writer, format string, quiet bool, report cleanReport) int {
	if format == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
		return 0
	}
	if quiet {
		return 0
	}
	if !report.Existed {
		_, _ = fmt.Fprintf(out, "No index store found at %s (nothing to clean)\n", report.StoreDir)
		return 0
	}
	if len(report.RemovedFiles) == 0 {
		_, _ = fmt.Fprintf(out, "Removed empty store directory %s\n", report.StoreDir)
		return 0
	}
	_, _ = fmt.Fprintf(out, "Cleaned %s (removed %d artifact(s): %s)\n",
		report.StoreDir, len(report.RemovedFiles), strings.Join(report.RemovedFiles, ", "))
	return 0
}

func runDoctor(args []string, out io.Writer, errOut io.Writer) int {
	cf, normFmt, absRoot, code := parseRepoCommandFlags("doctor", args, errOut)
	if code != 0 {
		return code
	}

	cfgPath := filepath.Join(absRoot, config.DefaultRCFileName)
	watchArgs := []string{"watch", absRoot}
	if strings.TrimSpace(cf.configPath) != "" {
		if p, absErr := filepath.Abs(cf.configPath); absErr == nil {
			cfgPath = p
		} else {
			cfgPath = cf.configPath
		}
		watchArgs = []string{"watch", "--config", cfgPath, absRoot}
	}

	report := doctorReport{
		Version:      Version,
		IndexVersion: storage.FormatVersion,
		RepoRoot:     absRoot,
		Healthy:      true,
		MCPConfig: map[string]any{
			"mcpServers": map[string]any{
				"gographctx": map[string]any{
					"command": "gographctx",
					"args":    watchArgs,
				},
			},
		},
	}

	_, cfgStatErr := os.Stat(cfgPath)
	report.Config.Path = cfgPath
	report.Config.Exists = cfgStatErr == nil

	cfg, cfgErr := loadRepoConfig(absRoot, cf)
	if cfgErr != nil {
		report.Healthy = false
		report.Config.Valid = false
		report.Config.Error = cfgErr.Error()
		cfg = config.DefaultConfig()
	} else {
		report.Config.Valid = true
	}
	report.Config.DataDir = cfg.DataDir
	report.Config.IgnoreFile = cfg.IgnoreFile
	report.Config.UseGitignore = cfg.UseGitignore

	ignoreName := strings.TrimSpace(cfg.IgnoreFile)
	if ignoreName == "" {
		ignoreName = config.DefaultIgnoreFileName
	}
	ggIgnorePath := filepath.Join(absRoot, ignoreName)
	gitIgnorePath := filepath.Join(absRoot, ".gitignore")
	_, ggStatErr := os.Stat(ggIgnorePath)
	_, gitStatErr := os.Stat(gitIgnorePath)
	report.Ignore = doctorIgnoreStatus{
		GGctxIgnorePath:   ggIgnorePath,
		GGctxIgnoreExists: ggStatErr == nil,
		GitignorePath:     gitIgnorePath,
		GitignoreExists:   gitStatErr == nil,
		UseGitignore:      cfg.UseGitignore,
	}
	if _, ignErr := config.LoadRepoIgnoreMatcher(absRoot, cfg); ignErr != nil {
		report.Ignore.Valid = false
		report.Ignore.Error = ignErr.Error()
		report.Healthy = false
	} else {
		report.Ignore.Valid = true
	}

	storeDir := resolveStoreDir(absRoot, cfg)
	snapPath := filepath.Join(storeDir, storage.SnapshotFileName)
	walPath := filepath.Join(storeDir, storage.WALFileName)
	report.Snapshot.StoreDir = storeDir
	report.Snapshot.Path = snapPath

	_, snapStatErr := os.Stat(snapPath)
	walInfo, walStatErr := os.Stat(walPath)
	switch {
	case snapStatErr != nil && !errors.Is(snapStatErr, os.ErrNotExist):
		report.Snapshot.Valid = false
		report.Snapshot.Error = snapStatErr.Error()
		report.Healthy = false
	case walStatErr != nil && !errors.Is(walStatErr, os.ErrNotExist):
		report.Snapshot.Exists = snapStatErr == nil
		report.Snapshot.Valid = false
		report.Snapshot.Error = walStatErr.Error()
		report.Healthy = false
	case snapStatErr == nil:
		report.Snapshot.Exists = true
		g, hdr, snapErr := storage.ReadSnapshot(snapPath)
		if snapErr != nil {
			report.Snapshot.Valid = false
			report.Snapshot.Error = snapErr.Error()
			report.Healthy = false
			break
		}
		var frames int
		if walStatErr == nil && walInfo.Size() > 0 {
			wres, walErr := storage.ReplayWAL(walPath, g, false)
			if walErr != nil {
				report.Snapshot.Valid = false
				report.Snapshot.Error = walErr.Error()
				report.Healthy = false
				break
			}
			frames = wres.FramesApplied
		}
		report.Snapshot.Valid = true
		report.Snapshot.FormatVersion = hdr.Version
		report.Snapshot.NodeCount = g.NodeCount()
		report.Snapshot.EdgeCount = g.EdgeCount()
		report.Snapshot.WALFramesApplied = frames
	case walStatErr == nil:
		report.Snapshot.Exists = false
		report.Snapshot.Valid = false
		report.Snapshot.Error = fmt.Sprintf("orphan WAL %s found without snapshot %s", walPath, storage.SnapshotFileName)
		report.Healthy = false
	default:
		report.Snapshot.Exists = false
		report.Snapshot.Valid = true
	}

	if normFmt == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else if !cf.quiet {
		writeDoctorText(out, report)
	}

	if !report.Healthy {
		return 1
	}
	return 0
}

func writeDoctorText(out io.Writer, r doctorReport) {
	_, _ = fmt.Fprintf(out, "GoGraphCtx Doctor (%s)\n", r.RepoRoot)
	_, _ = fmt.Fprintf(out, "  Version      : gographctx v%s (index format v%d)\n", r.Version, r.IndexVersion)

	cfgState := "defaults (no .ggctxrc)"
	if r.Config.Exists {
		if r.Config.Valid {
			cfgState = fmt.Sprintf("valid (%s)", r.Config.Path)
		} else {
			cfgState = fmt.Sprintf("INVALID (%s): %s", r.Config.Path, r.Config.Error)
		}
	} else if !r.Config.Valid {
		cfgState = fmt.Sprintf("INVALID (%s): %s", r.Config.Path, r.Config.Error)
	}
	_, _ = fmt.Fprintf(out, "  Config       : %s\n", cfgState)

	ggState := "absent"
	if r.Ignore.GGctxIgnoreExists {
		ggState = "present"
	}
	gitState := "absent"
	if r.Ignore.GitignoreExists {
		gitState = "present"
	}
	if !r.Ignore.UseGitignore {
		gitState += " (disabled)"
	}
	ignSuffix := "ok"
	if !r.Ignore.Valid {
		ignSuffix = "INVALID: " + r.Ignore.Error
	}
	_, _ = fmt.Fprintf(out, "  Ignore       : .ggctxignore=%s, .gitignore=%s (%s)\n", ggState, gitState, ignSuffix)

	snapState := fmt.Sprintf("not indexed yet (%s)", r.Snapshot.Path)
	if !r.Snapshot.Valid {
		snapState = fmt.Sprintf("CORRUPT (%s): %s", r.Snapshot.Path, r.Snapshot.Error)
	} else if r.Snapshot.Exists {
		snapState = fmt.Sprintf("valid (%s, v%d, %d nodes, %d edges, wal=%d frames)",
			r.Snapshot.Path, r.Snapshot.FormatVersion, r.Snapshot.NodeCount, r.Snapshot.EdgeCount, r.Snapshot.WALFramesApplied)
	}
	_, _ = fmt.Fprintf(out, "  Snapshot     : %s\n", snapState)

	mcpBytes, _ := json.MarshalIndent(r.MCPConfig, "", "  ")
	_, _ = fmt.Fprintf(out, "\nMCP Config Snippet:\n%s\n", mcpBytes)
}
