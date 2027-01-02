package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/roshankumar0036singh/gographctx/internal/config"
	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/mcp"
	"github.com/roshankumar0036singh/gographctx/internal/pipeline"
	"github.com/roshankumar0036singh/gographctx/internal/storage"
	"github.com/roshankumar0036singh/gographctx/internal/watcher"
)

// Version is injected at build time via -ldflags; defaults to dev version.
var Version = "0.4.0"

type commonFlags struct {
	configPath string
	verbose    bool
	quiet      bool
	force      bool
	workers    int
	format     string
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer, errOut io.Writer) int {
	if len(args) == 0 {
		printUsage(errOut)
		return 2
	}

	// Support top-level `--help` / `--version` shortcuts cleanly.
	switch args[0] {
	case "-h", "--help", "help":
		printUsage(out)
		return 0
	case "--version", "-v":
		return runVersion(args[1:], out, errOut)
	}

	subcmd := args[0]
	rest := args[1:]

	switch subcmd {
	case "version":
		return runVersion(rest, out, errOut)
	case "index":
		return runIndex(ctx, rest, out, errOut)
	case "serve":
		return runServe(ctx, rest, in, out, errOut)
	case "watch":
		return runWatch(ctx, rest, in, out, errOut)
	case "query":
		return runQuery(ctx, rest, out, errOut)
	case "stats":
		return runStats(rest, out, errOut)
	case "export":
		return runExport(rest, out, errOut)
	case "import":
		return runImport(rest, out, errOut)
	case "clean":
		return runClean(rest, out, errOut)
	case "doctor":
		return runDoctor(rest, out, errOut)
	case "completion":
		return runCompletion(rest, out, errOut)
	default:
		_, _ = fmt.Fprintf(errOut, "unknown command %q\n\n", subcmd)
		printUsage(errOut)
		return 2
	}
}

func registerCommonFlags(fs *flag.FlagSet, cf *commonFlags, defaultFormat string) {
	cf.format = defaultFormat
	fs.StringVar(&cf.configPath, "config", "", "path to .ggctxrc config file")
	fs.BoolVar(&cf.verbose, "verbose", false, "enable verbose logging to stderr")
	fs.BoolVar(&cf.quiet, "quiet", false, "suppress non-error output")
	fs.BoolVar(&cf.quiet, "q", false, "shorthand for --quiet")
	fs.BoolVar(&cf.force, "force", false, "force full re-index even if unchanged")
	fs.IntVar(&cf.workers, "workers", 0, "override parser/resolver worker count")
	fs.StringVar(&cf.format, "format", defaultFormat, "output format: json or text")
}

func validateFormat(format string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(format))
	if norm == "" {
		return "text", nil
	}
	if norm != "json" && norm != "text" {
		return "", fmt.Errorf("invalid --format %q (expected json or text)", format)
	}
	return norm, nil
}

func loadRepoConfig(repoPath string, cf commonFlags) (config.Config, error) {
	var cfg config.Config
	var err error
	if strings.TrimSpace(cf.configPath) != "" {
		cfg, err = config.LoadFromFile(cf.configPath)
	} else {
		cfg, err = config.Load(repoPath)
	}
	if err != nil {
		return config.Config{}, err
	}
	if cf.workers > 0 {
		cfg.Workers = cf.workers
	}
	if err := cfg.Validate(); err != nil {
		return config.Config{}, err
	}
	return cfg, nil
}

func resolveStoreDir(repoRoot string, cfg config.Config) string {
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir == "" {
		dataDir = config.DefaultDataDirName
	}
	if filepath.IsAbs(dataDir) {
		return dataDir
	}
	return filepath.Join(repoRoot, dataDir)
}

func loadOrIndexGraph(ctx context.Context, repoRoot string, cfg config.Config, force bool, verbose bool, errOut io.Writer) (*graph.Graph, error) {
	storeDir := resolveStoreDir(repoRoot, cfg)
	snapPath := filepath.Join(storeDir, storage.SnapshotFileName)
	if !force {
		if _, err := os.Stat(snapPath); err == nil {
			store, g, lstats, loadErr := storage.LoadStore(
				storeDir,
				storage.WriteOptions{Compress: cfg.CompressSnapshots, Sync: cfg.SyncWrites},
				storage.WALOptions{Sync: cfg.SyncWrites, CompactThresholdBytes: cfg.WALCompactThresholdBytes},
				storage.LoadOptions{AllowTrailingPartialWAL: true},
			)
			if loadErr == nil && lstats.HasSnapshot {
				_ = store.Close()
				if verbose {
					_, _ = fmt.Fprintf(errOut, "loaded index (%d nodes, %d edges, wal=%d frames) in %.1fms\n",
						g.NodeCount(), g.EdgeCount(), lstats.WALFramesApplied, lstats.DurationMs)
				}
				return g, nil
			}
			if store != nil {
				_ = store.Close()
			}
			if errors.Is(loadErr, storage.ErrVersionMismatch) {
				return nil, loadErr
			}
		}
	}

	if verbose {
		_, _ = fmt.Fprintf(errOut, "indexing %s...\n", repoRoot)
	}
	res, err := pipeline.IndexRepository(ctx, repoRoot, cfg, pipeline.IndexOptions{Force: force, StoreDir: storeDir})
	if err != nil {
		return nil, err
	}
	if verbose {
		_, _ = fmt.Fprint(errOut, res.FormatSummary())
	}
	return res.Graph, nil
}

func runVersion(args []string, out io.Writer, errOut io.Writer) int {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var format string
	fs.StringVar(&format, "format", "text", "output format: json or text")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	normFmt, err := validateFormat(format)
	if err != nil {
		_, _ = fmt.Fprintln(errOut, err)
		return 2
	}
	if normFmt == "json" {
		_ = json.NewEncoder(out).Encode(map[string]any{
			"version":       Version,
			"index_version": storage.FormatVersion,
		})
		return 0
	}
	_, _ = fmt.Fprintf(out, "gographctx v%s (index format v%d)\n", Version, storage.FormatVersion)
	return 0
}

func runIndex(ctx context.Context, args []string, out io.Writer, errOut io.Writer) int {
	fs := flag.NewFlagSet("index", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var cf commonFlags
	registerCommonFlags(fs, &cf, "text")
	progressMode := fs.String("progress", "", "stream stage events to stderr: json (NDJSON)")
	if err := fs.Parse(reorderFlagsBeforeArgs(args, map[string]bool{"format": true, "config": true, "workers": true, "progress": true})); err != nil {
		return 2
	}
	normFmt, err := validateFormat(cf.format)
	if err != nil {
		_, _ = fmt.Fprintln(errOut, err)
		return 2
	}
	opts := pipeline.IndexOptions{Force: cf.force}
	switch *progressMode {
	case "":
	case "json":
		enc := json.NewEncoder(errOut) // one event per line
		opts.Progress = func(ev pipeline.ProgressEvent) { _ = enc.Encode(ev) }
	default:
		_, _ = fmt.Fprintf(errOut, "invalid --progress %q: must be json\n", *progressMode)
		return 2
	}

	target := "."
	if fs.NArg() > 0 {
		target = fs.Arg(0)
	}
	absRoot, err := filepath.Abs(target)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "resolve path: %v\n", err)
		return 1
	}
	cfg, err := loadRepoConfig(absRoot, cf)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "load config: %v\n", err)
		return 1
	}

	res, err := pipeline.IndexRepository(ctx, absRoot, cfg, opts)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "index failed: %v\n", err)
		return 1
	}
	if cf.verbose && !cf.quiet && len(res.Errors) > 0 {
		for _, fe := range res.Errors {
			_, _ = fmt.Fprintf(errOut, "warn: %v\n", fe)
		}
	}

	if normFmt == "json" {
		errStrings := make([]string, len(res.Errors))
		for i, e := range res.Errors {
			errStrings[i] = e.Error()
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"repo_root":     res.RepoRoot,
			"snapshot_path": res.SnapshotPath,
			"stats":         res.Stats,
			"timings_ms": map[string]float64{
				"discover": float64(res.Timings.Discover.Microseconds()) / 1000.0,
				"parse":    float64(res.Timings.Parse.Microseconds()) / 1000.0,
				"build":    float64(res.Timings.Build.Microseconds()) / 1000.0,
				"resolve":  float64(res.Timings.Resolve.Microseconds()) / 1000.0,
				"finalize": float64(res.Timings.Finalize.Microseconds()) / 1000.0,
				"persist":  float64(res.Timings.Persist.Microseconds()) / 1000.0,
				"total":    float64(res.Timings.Total.Microseconds()) / 1000.0,
			},
			"errors": errStrings,
		})
		return 0
	}

	if !cf.quiet {
		_, _ = fmt.Fprint(out, res.FormatSummary())
	}
	return 0
}

func runServe(ctx context.Context, args []string, in io.Reader, out io.Writer, errOut io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var cf commonFlags
	var httpAddr string
	var corsOrigins string
	httpOptions := mcp.HTTPOptions{AuthToken: os.Getenv("GGCTX_HTTP_TOKEN")}
	registerCommonFlags(fs, &cf, "json")
	fs.StringVar(&httpAddr, "http", "", "serve MCP over Streamable HTTP/SSE instead of stdio (e.g. 127.0.0.1:8765)")
	fs.StringVar(&httpOptions.AuthToken, "auth-token", httpOptions.AuthToken, "require this bearer token for HTTP requests (default: GGCTX_HTTP_TOKEN)")
	fs.BoolVar(&httpOptions.AllowInsecureRemote, "allow-insecure-remote", false, "allow non-loopback HTTP binds without authentication")
	fs.StringVar(&corsOrigins, "cors-origin", "", "comma-separated allowed CORS origins (defaults to localhost/127.0.0.1/::1)")
	if err := fs.Parse(reorderFlagsBeforeArgs(args, map[string]bool{"format": true, "config": true, "workers": true, "http": true, "auth-token": true, "cors-origin": true})); err != nil {
		return 2
	}
	httpOptions.AllowedOrigins = parseCORSOrigins(corsOrigins)
	if strings.TrimSpace(httpAddr) != "" {
		if err := mcp.ValidateHTTPListenAddr(httpAddr, httpOptions); err != nil {
			_, _ = fmt.Fprintf(errOut, "%v\n", err)
			return 2
		}
	}

	target := "."
	if fs.NArg() > 0 {
		target = fs.Arg(0)
	}
	absRoot, err := filepath.Abs(target)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "resolve path: %v\n", err)
		return 1
	}
	cfg, err := loadRepoConfig(absRoot, cf)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "load config: %v\n", err)
		return 1
	}

	g, err := loadOrIndexGraph(ctx, absRoot, cfg, cf.force, cf.verbose && !cf.quiet, errOut)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "serve prepare index: %v\n", err)
		return 1
	}

	handler := mcp.NewHandler(g, mcp.FormatterConfig{
		RepoRoot:           absRoot,
		DefaultTokenBudget: cfg.TokenBudget,
	})
	srv := mcp.NewServer(handler, in, out, errOut)
	if strings.TrimSpace(httpAddr) != "" {
		if err := srv.ServeHTTPWithOptions(ctx, httpAddr, httpOptions); err != nil {
			_, _ = fmt.Fprintf(errOut, "mcp http server error: %v\n", err)
			return 1
		}
		return 0
	}
	if err := srv.Serve(ctx); err != nil {
		_, _ = fmt.Fprintf(errOut, "mcp server error: %v\n", err)
		return 1
	}
	return 0
}

func runWatch(ctx context.Context, args []string, in io.Reader, out io.Writer, errOut io.Writer) int {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var cf commonFlags
	var noMCP bool
	var httpAddr string
	var corsOrigins string
	httpOptions := mcp.HTTPOptions{AuthToken: os.Getenv("GGCTX_HTTP_TOKEN")}
	registerCommonFlags(fs, &cf, "text")
	fs.BoolVar(&noMCP, "no-mcp", false, "run file watcher only without stdio MCP server")
	fs.StringVar(&httpAddr, "http", "", "serve MCP over Streamable HTTP/SSE instead of stdio (e.g. 127.0.0.1:8765)")
	fs.StringVar(&httpOptions.AuthToken, "auth-token", httpOptions.AuthToken, "require this bearer token for HTTP requests (default: GGCTX_HTTP_TOKEN)")
	fs.BoolVar(&httpOptions.AllowInsecureRemote, "allow-insecure-remote", false, "allow non-loopback HTTP binds without authentication")
	fs.StringVar(&corsOrigins, "cors-origin", "", "comma-separated allowed CORS origins (defaults to localhost/127.0.0.1/::1)")
	if err := fs.Parse(reorderFlagsBeforeArgs(args, map[string]bool{"format": true, "config": true, "workers": true, "http": true, "auth-token": true, "cors-origin": true})); err != nil {
		return 2
	}
	httpOptions.AllowedOrigins = parseCORSOrigins(corsOrigins)
	if strings.TrimSpace(httpAddr) != "" {
		if err := mcp.ValidateHTTPListenAddr(httpAddr, httpOptions); err != nil {
			_, _ = fmt.Fprintf(errOut, "%v\n", err)
			return 2
		}
	}

	target := "."
	if fs.NArg() > 0 {
		target = fs.Arg(0)
	}
	absRoot, err := filepath.Abs(target)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "resolve path: %v\n", err)
		return 1
	}
	cfg, err := loadRepoConfig(absRoot, cf)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "load config: %v\n", err)
		return 1
	}

	eng, err := watcher.NewIncrementalEngine(ctx, absRoot, cfg, pipeline.IndexOptions{Force: cf.force})
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "watch init failed: %v\n", err)
		return 1
	}
	defer func() { _ = eng.Close() }()

	watchOut := errOut
	if noMCP {
		watchOut = out
	}
	if cf.quiet {
		watchOut = io.Discard
	}

	fw, err := watcher.NewFileWatcher(eng, cfg, watcher.WatchOptions{
		Debounce: cfg.DebounceDuration(),
		Writer:   watchOut,
		OnError: func(werr error) {
			_, _ = fmt.Fprintf(errOut, "watch error: %v\n", werr)
		},
	})
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "start watcher: %v\n", err)
		return 1
	}
	defer func() { _ = fw.Close() }()

	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	watchErrCh := make(chan error, 1)
	go func() {
		watchErrCh <- fw.Start(watchCtx)
	}()

	if cf.verbose && !cf.quiet {
		_, _ = fmt.Fprintf(errOut, "watching %s (%d directories)...\n", absRoot, fw.WatchedDirCount())
	}

	if !noMCP {
		handler := mcp.NewHandler(eng.Graph(), mcp.FormatterConfig{
			RepoRoot:           absRoot,
			DefaultTokenBudget: cfg.TokenBudget,
		})
		srv := mcp.NewServer(handler, in, out, errOut)
		var srvErr error
		if strings.TrimSpace(httpAddr) != "" {
			srvErr = srv.ServeHTTPWithOptions(watchCtx, httpAddr, httpOptions)
		} else {
			srvErr = srv.Serve(watchCtx)
		}
		if srvErr != nil {
			_, _ = fmt.Fprintf(errOut, "mcp server error: %v\n", srvErr)
			cancel()
			<-watchErrCh
			return 1
		}
		cancel()
		<-watchErrCh
		return 0
	}

	<-watchCtx.Done()
	if err := <-watchErrCh; err != nil {
		_, _ = fmt.Fprintf(errOut, "watcher stopped with error: %v\n", err)
		return 1
	}
	return 0
}

func runQuery(ctx context.Context, args []string, out io.Writer, errOut io.Writer) int {
	fs := flag.NewFlagSet("query", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var cf commonFlags
	var repoPath, rawArgsJSON, symbolArg, fileArg, targetArg, fromArg, toArg string
	var limitArg, depthArg int
	registerCommonFlags(fs, &cf, "json")
	fs.StringVar(&repoPath, "path", ".", "repository root path")
	fs.StringVar(&rawArgsJSON, "args", "", "JSON tool arguments object")
	fs.StringVar(&symbolArg, "symbol", "", "symbol name or QName shorthand")
	fs.StringVar(&fileArg, "file", "", "repo-relative file path shorthand")
	fs.StringVar(&targetArg, "target", "", "get_dependencies target path or package")
	fs.IntVar(&limitArg, "limit", 0, "max results")
	fs.IntVar(&depthArg, "depth", 0, "max traversal depth (get_impact, get_hierarchy, trace_path)")
	fs.StringVar(&fromArg, "from", "", "trace_path source symbol")
	fs.StringVar(&toArg, "to", "", "trace_path target symbol")
	if err := fs.Parse(reorderFlagsBeforeArgs(args, map[string]bool{
		"format": true, "config": true, "workers": true, "path": true,
		"args": true, "symbol": true, "file": true, "target": true, "limit": true, "depth": true,
		"from": true, "to": true,
	})); err != nil {
		return 2
	}
	normFmt, err := validateFormat(cf.format)
	if err != nil {
		_, _ = fmt.Fprintln(errOut, err)
		return 2
	}
	if fs.NArg() == 0 {
		_, _ = fmt.Fprintln(errOut, "query requires <tool> name (e.g. find_symbol, get_callers, repo_overview)")
		return 2
	}

	toolName := fs.Arg(0)
	if fs.NArg() > 1 && rawArgsJSON == "" {
		arg1 := fs.Arg(1)
		switch toolName {
		case "file_outline", "find_dead_code":
			if fileArg == "" {
				fileArg = arg1
			}
		case "repo_overview":
			if repoPath == "." {
				repoPath = arg1
			}
		case "get_dependencies":
			if targetArg == "" && symbolArg == "" && fileArg == "" {
				targetArg = arg1
			}
		case "trace_path":
			if fromArg == "" {
				fromArg = arg1
			}
			if fs.NArg() > 2 && toArg == "" {
				toArg = fs.Arg(2)
			}
		default:
			if symbolArg == "" {
				symbolArg = arg1
			}
		}
	}

	absRoot, err := filepath.Abs(repoPath)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "resolve path: %v\n", err)
		return 1
	}
	fileArg = queryPath(absRoot, fileArg)
	targetArg = queryPath(absRoot, targetArg)
	cfg, err := loadRepoConfig(absRoot, cf)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "load config: %v\n", err)
		return 1
	}

	g, err := loadOrIndexGraph(ctx, absRoot, cfg, cf.force, cf.verbose && !cf.quiet, errOut)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "query load index: %v\n", err)
		return 1
	}

	payloadJSON := json.RawMessage(rawArgsJSON)
	if strings.TrimSpace(rawArgsJSON) == "" {
		argMap := make(map[string]any)
		switch toolName {
		case "find_symbol":
			if symbolArg != "" {
				argMap["name"] = symbolArg
			}
			if fileArg != "" {
				argMap["file"] = fileArg
			}
		case "search_code":
			if symbolArg != "" {
				argMap["name_pattern"] = symbolArg
			}
			if fileArg != "" {
				argMap["file_pattern"] = fileArg
			}
		case "file_outline":
			if fileArg != "" {
				argMap["file"] = fileArg
			}
		case "get_callers", "get_callees", "get_impact", "get_hierarchy", "find_references", "get_symbol_source":
			if symbolArg != "" {
				argMap["symbol"] = symbolArg
			}
			if fileArg != "" {
				argMap["file"] = fileArg
			}
			if depthArg > 0 && (toolName == "get_impact" || toolName == "get_hierarchy") {
				argMap["max_depth"] = depthArg
			}
		case "find_dead_code":
			if fileArg != "" {
				argMap["file_pattern"] = fileArg
			}
		case "get_dependencies":
			target := targetArg
			if target == "" {
				target = symbolArg
			}
			if target == "" {
				target = fileArg
			}
			if target != "" {
				argMap["target"] = target
			}
		case "trace_path":
			if fromArg != "" {
				argMap["from_symbol"] = fromArg
			}
			if toArg != "" {
				argMap["to_symbol"] = toArg
			}
			if depthArg > 0 {
				argMap["max_depth"] = depthArg
			}
		}
		if limitArg > 0 {
			switch toolName {
			case "trace_path":
				argMap["max_paths"] = limitArg
			case "get_symbol_source":
				argMap["max_lines"] = limitArg
			default:
				argMap["limit"] = limitArg
			}
		}
		encoded, _ := json.Marshal(argMap)
		payloadJSON = encoded
	}

	handler := mcp.NewHandler(g, mcp.FormatterConfig{
		RepoRoot:           absRoot,
		DefaultTokenBudget: cfg.TokenBudget,
	})
	respBytes, err := handler.HandleCall(ctx, toolName, payloadJSON)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "query %q failed: %v\n", toolName, err)
		if errors.Is(err, mcp.ErrInvalidArgs) || errors.Is(err, mcp.ErrUnknownTool) {
			return 2
		}
		return 1
	}

	if normFmt == "json" {
		var v any
		if json.Unmarshal(respBytes, &v) == nil {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			_ = enc.Encode(v)
			return 0
		}
		_, _ = fmt.Fprintf(out, "%s\n", respBytes)
		return 0
	}

	var parsed mcp.FormattedResponse
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		_, _ = fmt.Fprintf(out, "%s\n", respBytes)
		return 0
	}
	_, _ = fmt.Fprintf(out, "[%s] %s (returned %d/%d, confidence=%s, ~%d tokens)\n",
		parsed.Tool, parsed.Summary, parsed.Returned, parsed.Total,
		parsed.ConfidenceSummary.OverallLabel, parsed.Metadata.EstimatedTokens)
	prettyData, _ := json.MarshalIndent(parsed.Data, "", "  ")
	_, _ = fmt.Fprintf(out, "%s\n", prettyData)
	return 0
}

func runStats(args []string, out io.Writer, errOut io.Writer) int {
	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var cf commonFlags
	registerCommonFlags(fs, &cf, "text")
	byTier := fs.Bool("by-tier", false, "include edge counts grouped by resolution tier")
	byLanguage := fs.Bool("by-language", false, "include node counts grouped by language")
	lang := fs.Bool("lang", false, "show files, functions, edges, and call status for each language")
	audit := fs.Bool("audit", false, "show unresolved call patterns and call confidence counts")
	if err := fs.Parse(reorderFlagsBeforeArgs(args, map[string]bool{"format": true, "config": true, "workers": true})); err != nil {
		return 2
	}
	normFmt, err := validateFormat(cf.format)
	if err != nil {
		_, _ = fmt.Fprintln(errOut, err)
		return 2
	}

	target := "."
	if fs.NArg() > 0 {
		target = fs.Arg(0)
	}
	absRoot, err := filepath.Abs(target)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "resolve path: %v\n", err)
		return 1
	}
	cfg, err := loadRepoConfig(absRoot, cf)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "load config: %v\n", err)
		return 1
	}

	storeDir := resolveStoreDir(absRoot, cfg)
	snapPath := filepath.Join(storeDir, storage.SnapshotFileName)
	if _, statErr := os.Stat(snapPath); statErr != nil {
		_, _ = fmt.Fprintf(errOut, "no index found at %s (run `gographctx index %s` first)\n", snapPath, target)
		return 1
	}

	start := time.Now()
	store, g, lstats, err := storage.LoadStore(
		storeDir,
		storage.WriteOptions{Compress: cfg.CompressSnapshots, Sync: cfg.SyncWrites},
		storage.WALOptions{Sync: cfg.SyncWrites, CompactThresholdBytes: cfg.WALCompactThresholdBytes},
		storage.LoadOptions{AllowTrailingPartialWAL: true},
	)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "load index failed: %v\n", err)
		return 1
	}
	_ = store.Close()

	repoStats := g.Stats()
	if normFmt == "json" {
		payload := map[string]any{
			"repo_root":     absRoot,
			"snapshot_path": snapPath,
			"load_ms":       float64(time.Since(start).Microseconds()) / 1000.0,
			"wal_frames":    lstats.WALFramesApplied,
			"snapshot_hdr":  lstats.SnapshotHeader,
			"graph_stats":   repoStats,
		}
		if *byTier {
			tierMap := make(map[string]int, len(repoStats.EdgesByTier))
			for t, cnt := range repoStats.EdgesByTier {
				tierMap[t.String()] = cnt
			}
			payload["by_tier"] = tierMap
		}
		if *byLanguage {
			payload["by_language"] = repoStats.NodesByLanguage
		}
		if *lang {
			payload["languages"] = g.LanguageBreakdown()
		}
		if *audit {
			payload["audit"] = g.ResolutionAudit()
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}

	if !cf.quiet {
		_, _ = fmt.Fprintf(out, "GoGraphCtx Index Stats (%s)\n", absRoot)
		_, _ = fmt.Fprintf(out, "  Snapshot : %s (load: %.1fms, wal frames: %d)\n",
			snapPath, float64(time.Since(start).Microseconds())/1000.0, lstats.WALFramesApplied)
		_, _ = fmt.Fprintf(out, "  Files    : %d\n", repoStats.FileCount)
		_, _ = fmt.Fprintf(out, "  Nodes    : %d\n", repoStats.NodeCount)
		_, _ = fmt.Fprintf(out, "  Edges    : %d (coverage: %.1f%%)\n", repoStats.EdgeCount, repoStats.ResolutionCoverage*100)
		_, _ = fmt.Fprintf(out, "  CallSites: %d\n", repoStats.CallSiteCount)
		if len(repoStats.NodesByLanguage) > 0 {
			langs := make([]string, 0, len(repoStats.NodesByLanguage))
			for l := range repoStats.NodesByLanguage {
				langs = append(langs, l)
			}
			slices.Sort(langs)
			var parts []string
			for _, l := range langs {
				parts = append(parts, fmt.Sprintf("%s=%d", l, repoStats.NodesByLanguage[l]))
			}
			_, _ = fmt.Fprintf(out, "  Languages: %s\n", strings.Join(parts, ", "))
		}
	}
	if *lang {
		writeLanguageBreakdown(out, g.LanguageBreakdown())
	}
	if *audit {
		writeResolutionAudit(out, g.ResolutionAudit())
	}
	if *byTier {
		_, _ = fmt.Fprintln(out, "  By Tier:")
		if len(repoStats.EdgesByTier) == 0 {
			_, _ = fmt.Fprintln(out, "    (none)")
		} else {
			tiers := make([]graph.ResolutionTier, 0, len(repoStats.EdgesByTier))
			for t := range repoStats.EdgesByTier {
				tiers = append(tiers, t)
			}
			slices.Sort(tiers)
			for _, t := range tiers {
				_, _ = fmt.Fprintf(out, "    %-20s %d\n", t.String(), repoStats.EdgesByTier[t])
			}
		}
	}
	if *byLanguage {
		_, _ = fmt.Fprintln(out, "  By Language:")
		if len(repoStats.NodesByLanguage) == 0 {
			_, _ = fmt.Fprintln(out, "    (none)")
		} else {
			langs := make([]string, 0, len(repoStats.NodesByLanguage))
			for l := range repoStats.NodesByLanguage {
				langs = append(langs, l)
			}
			slices.Sort(langs)
			for _, l := range langs {
				_, _ = fmt.Fprintf(out, "    %-20s %d\n", l, repoStats.NodesByLanguage[l])
			}
		}
	}
	return 0
}

func writeLanguageBreakdown(out io.Writer, breakdown map[string]graph.LanguageStats) {
	_, _ = fmt.Fprintln(out, "\nLanguages")
	if len(breakdown) == 0 {
		_, _ = fmt.Fprintln(out, "  (none)")
		return
	}
	languages := make([]string, 0, len(breakdown))
	for language := range breakdown {
		languages = append(languages, language)
	}
	slices.Sort(languages)
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "  LANGUAGE\tFILES\tNODES\tFUNCTIONS\tEDGES\tRESOLVED\tEXTERNAL\tAMBIGUOUS\tUNRESOLVED")
	for _, language := range languages {
		s := breakdown[language]
		_, _ = fmt.Fprintf(tw, "  %s\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\n", language, s.Files, s.Nodes, s.Functions, s.Edges,
			s.ResolvedCalls, s.ExternalCalls, s.AmbiguousCalls, s.UnresolvedCalls)
	}
	_ = tw.Flush()
}

func writeResolutionAudit(out io.Writer, audit graph.ResolutionAudit) {
	_, _ = fmt.Fprintln(out, "\nResolution audit")
	_, _ = fmt.Fprintf(out, "  Call edges: certain=%d, likely=%d\n", audit.CertainCallEdges, audit.LikelyCallEdges)
	_, _ = fmt.Fprintf(out, "  Call sites: unresolved=%d, ambiguous=%d, external=%d\n", audit.UnresolvedCallSites, audit.AmbiguousCallSites, audit.ExternalCallSites)
	writePatterns := func(title string, patterns []graph.AuditPattern) {
		_, _ = fmt.Fprintf(out, "  %s:\n", title)
		if len(patterns) == 0 {
			_, _ = fmt.Fprintln(out, "    (none)")
		}
		for _, p := range patterns {
			_, _ = fmt.Fprintf(out, "    %d %q\n", p.Count, p.Pattern)
		}
	}
	writePatterns("Top unresolved reasons", audit.TopUnresolvedReasons)
	writePatterns("Top unresolved expressions", audit.TopUnresolvedExpressions)
}

// reorderFlagsBeforeArgs moves flags placed after positional arguments (e.g.
// `index ./repo --force --format json`) ahead of positional arguments so Go's
// stdlib flag.FlagSet parses both positions naturally.
func reorderFlagsBeforeArgs(args []string, valueFlags map[string]bool) []string {
	var flags, positionals []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positionals = append(positionals, args[i:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flags = append(flags, a)
			name := strings.TrimLeft(a, "-")
			if !strings.Contains(name, "=") && valueFlags[name] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		positionals = append(positionals, a)
	}
	return append(flags, positionals...)
}

// parseCORSOrigins splits a comma-separated --cors-origin value into a trimmed
// allowlist of origins. Empty entries are ignored.
func parseCORSOrigins(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func runExport(args []string, out io.Writer, errOut io.Writer) int {
	var cf commonFlags
	var outPath string
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	fs.SetOutput(errOut)
	registerCommonFlags(fs, &cf, "text")
	fs.StringVar(&outPath, "out", "", "destination bundle path (default <repo>.ggctx.tar.gz)")
	reordered := reorderFlagsBeforeArgs(args, map[string]bool{
		"config":  true,
		"workers": true,
		"format":  true,
		"out":     true,
	})
	if err := fs.Parse(reordered); err != nil {
		return 2
	}
	normFmt, err := validateFormat(cf.format)
	if err != nil {
		_, _ = fmt.Fprintln(errOut, err)
		return 2
	}
	repoPath := "."
	if fs.NArg() > 0 {
		repoPath = fs.Arg(0)
	}
	absRoot, err := filepath.Abs(repoPath)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "resolve repo path: %v\n", err)
		return 1
	}
	cfg, err := loadRepoConfig(absRoot, cf)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "load config: %v\n", err)
		return 1
	}
	storeDir := resolveStoreDir(absRoot, cfg)
	if strings.TrimSpace(outPath) == "" {
		outPath = filepath.Base(absRoot) + ".ggctx.tar.gz"
	}
	absOut, err := filepath.Abs(outPath)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "resolve output path: %v\n", err)
		return 1
	}
	meta, err := storage.ExportBundle(storeDir, filepath.Base(absRoot), absOut)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "export bundle failed: %v\n", err)
		return 1
	}
	if normFmt == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"bundle_path": absOut,
			"store_dir":   storeDir,
			"metadata":    meta,
		})
		return 0
	}
	if !cf.quiet {
		_, _ = fmt.Fprintf(out, "Exported bundle %s (%d nodes, %d edges, manifest=%v)\n",
			absOut, meta.NodeCount, meta.EdgeCount, meta.HasManifest)
	}
	return 0
}

func runImport(args []string, out io.Writer, errOut io.Writer) int {
	var cf commonFlags
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(errOut)
	registerCommonFlags(fs, &cf, "text")
	reordered := reorderFlagsBeforeArgs(args, map[string]bool{
		"config":  true,
		"workers": true,
		"format":  true,
	})
	if err := fs.Parse(reordered); err != nil {
		return 2
	}
	normFmt, err := validateFormat(cf.format)
	if err != nil {
		_, _ = fmt.Fprintln(errOut, err)
		return 2
	}
	if fs.NArg() < 1 {
		_, _ = fmt.Fprintln(errOut, "usage: gographctx import <bundle-path> [repo-path] [--force]")
		return 2
	}
	bundlePath, err := filepath.Abs(fs.Arg(0))
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "resolve bundle path: %v\n", err)
		return 1
	}
	repoPath := "."
	if fs.NArg() > 1 {
		repoPath = fs.Arg(1)
	}
	absRoot, err := filepath.Abs(repoPath)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "resolve repo path: %v\n", err)
		return 1
	}
	cfg, err := loadRepoConfig(absRoot, cf)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "load config: %v\n", err)
		return 1
	}
	storeDir := resolveStoreDir(absRoot, cfg)
	meta, err := storage.ImportBundle(bundlePath, storeDir, cf.force)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "import bundle failed: %v\n", err)
		return 1
	}
	if normFmt == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"bundle_path": bundlePath,
			"store_dir":   storeDir,
			"metadata":    meta,
		})
		return 0
	}
	if !cf.quiet {
		_, _ = fmt.Fprintf(out, "Imported bundle %s -> %s (%d nodes, %d edges, manifest=%v)\n",
			bundlePath, storeDir, meta.NodeCount, meta.EdgeCount, meta.HasManifest)
	}
	return 0
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `GoGraphCtx — fast, confidence-aware code graph indexer & MCP server

Usage:
  gographctx <command> [flags] [args]

Commands:
  index <path>                 Index a repository to .ggctx/index.ggctx
  serve [path] [--http addr]   Start MCP JSON-RPC server over stdio or HTTP/SSE
  watch [path] [--http addr]   Watch repository changes and serve/update live graph
  query <tool> [args]          Run an MCP tool query against the indexed graph
  stats <path> [--lang] [--audit]  Display index statistics without tree-sitter overhead
  export [path] [--out file]   Export index + manifest to a portable .ggctx.tar.gz bundle
  import <bundle> [path]       Import a portable bundle into .ggctx/index.ggctx
  clean [path]                 Remove index artifacts from the store directory
  doctor [path]                Validate config, ignore files, snapshot integrity, and print MCP snippet
  version                      Print gographctx and index format version
  completion <shell>           Generate shell completion script

Common Flags:
  --config <file>              Path to .ggctxrc config file
  --force                      Force full re-index
  --workers <n>                Worker concurrency override
  --format <json|text>         Output format
  --progress json              (index) Stream NDJSON stage events to stderr
  --verbose                    Verbose logging to stderr
  -q, --quiet                  Suppress non-error output
`)
}
