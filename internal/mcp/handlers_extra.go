package mcp

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
)

func (h *Handler) handleFindDeadCode(v *graph.ReadView, rawArgs json.RawMessage) (ToolPayload, error) {
	var args struct {
		FilePattern        string   `json:"file_pattern"`
		Kinds              []string `json:"kinds"`
		ExcludeExported    *bool    `json:"exclude_exported"`
		IncludeEntrypoints bool     `json:"include_entrypoints"`
		IncludeLikely      *bool    `json:"include_likely"`
		Limit              int      `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return ToolPayload{}, err
	}

	limit := clampLimit(args.Limit, defaultToolLimit, maxToolLimit)
	var kinds []graph.NodeKind
	for _, rawKind := range args.Kinds {
		if strings.TrimSpace(rawKind) == "" {
			continue
		}
		k, err := graph.ParseNodeKind(rawKind)
		if err != nil {
			return ToolPayload{}, fmt.Errorf("%w: %v", ErrInvalidArgs, err)
		}
		kinds = append(kinds, k)
	}

	excludeExported := true
	if args.ExcludeExported != nil {
		excludeExported = *args.ExcludeExported
	}
	includeLikely := true
	if args.IncludeLikely != nil {
		includeLikely = *args.IncludeLikely
	}

	res := v.FindDeadCode(graph.DeadCodeQuery{
		FilePattern:        h.formatter.StripRepoPath(args.FilePattern),
		Kinds:              kinds,
		IncludeExported:    !excludeExported,
		IncludeEntrypoints: args.IncludeEntrypoints,
		IncludeLikely:      includeLikely,
		Limit:              limit,
	})

	summaries := make([]SymbolSummary, len(res.Nodes))
	for i, n := range res.Nodes {
		summaries[i] = h.toSymbolSummary(n)
	}

	return ToolPayload{
		Summary:      fmt.Sprintf("Found %d potentially unused symbol(s) (showing %d)", res.Total, len(summaries)),
		Total:        res.Total,
		MaxItems:     len(summaries),
		PreTruncated: res.Truncated,
		BuildEnvelope: func(n int) (int, any) {
			n = min(n, len(summaries))
			return n, map[string]any{
				"symbols": summaries[:n],
			}
		},
	}, nil
}

func (h *Handler) handleGetDependencies(v *graph.ReadView, rawArgs json.RawMessage) (ToolPayload, error) {
	var args struct {
		Target          string `json:"target"`
		Direction       string `json:"direction"`
		IncludeExternal *bool  `json:"include_external"`
		DetectCycles    *bool  `json:"detect_cycles"`
		Limit           int    `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return ToolPayload{}, err
	}

	dir := strings.ToLower(strings.TrimSpace(args.Direction))
	if dir == "" {
		dir = "both"
	}
	switch dir {
	case "both", "imports", "importers":
	default:
		return ToolPayload{}, fmt.Errorf("%w: invalid direction %q (expected both, imports, or importers)", ErrInvalidArgs, args.Direction)
	}

	target := strings.TrimSpace(args.Target)
	if target != "" && target != "*" {
		target = h.formatter.StripRepoPath(target)
	}

	includeExternal := true
	if args.IncludeExternal != nil {
		includeExternal = *args.IncludeExternal
	}
	detectCycles := target == "" || target == "*"
	if args.DetectCycles != nil {
		detectCycles = *args.DetectCycles
	}
	limit := clampLimit(args.Limit, defaultToolLimit, maxToolLimit)

	res := v.GetDependencies(graph.DependenciesQuery{
		Target:          target,
		Direction:       dir,
		IncludeExternal: includeExternal,
		DetectCycles:    detectCycles,
		Limit:           limit,
	})

	if res.Matched == 0 && target != "" && target != "*" {
		return ToolPayload{
			Summary:  fmt.Sprintf("No indexed files matched dependency target %q", target),
			Total:    0,
			MaxItems: 0,
			BuildEnvelope: func(_ int) (int, any) {
				return 0, map[string]any{
					"found":   false,
					"target":  target,
					"cycles":  res.Cycles,
					"imports": []graph.DependencyEdge{},
				}
			},
		}, nil
	}

	return ToolPayload{
		Summary:      fmt.Sprintf("Dependencies for %s (%d file(s)): %d import(s), %d importer(s), %d cycle(s)", target, res.Matched, len(res.Imports), len(res.Importers), len(res.Cycles)),
		Total:        res.Total,
		MaxItems:     res.Returned,
		PreTruncated: res.Truncated,
		BuildEnvelope: func(n int) (int, any) {
			imps := res.Imports
			imprs := res.Importers
			rem := n
			if len(imps) > rem {
				imps = imps[:rem]
				imprs = nil
			} else {
				rem -= len(imps)
				if len(imprs) > rem {
					imprs = imprs[:rem]
				}
			}
			return len(imps) + len(imprs), map[string]any{
				"found":         true,
				"target":        res.Target,
				"matched_files": res.Matched,
				"imports":       imps,
				"importers":     imprs,
				"cycles":        res.Cycles,
			}
		},
	}, nil
}

type sourceLine struct {
	Line uint32 `json:"line"`
	Text string `json:"text"`
}

func (h *Handler) handleGetSymbolSource(v *graph.ReadView, rawArgs json.RawMessage) (ToolPayload, error) {
	var args struct {
		Symbol       string `json:"symbol"`
		File         string `json:"file"`
		ContextLines int    `json:"context_lines"`
		MaxLines     int    `json:"max_lines"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return ToolPayload{}, err
	}
	if strings.TrimSpace(args.Symbol) == "" {
		return ToolPayload{}, fmt.Errorf("%w: symbol is required", ErrInvalidArgs)
	}

	ctxLines := args.ContextLines
	if ctxLines < 0 {
		ctxLines = 0
	} else if ctxLines > 50 {
		ctxLines = 50
	}
	maxLines := clampLimit(args.MaxLines, 200, 500)

	target, candidates, err := h.resolveTargetNode(v, args.Symbol, args.File)
	if err != nil {
		return ToolPayload{}, err
	}
	if len(candidates) > 1 {
		return h.buildAmbiguousPayload(args.Symbol, candidates), nil
	}
	if target.UID.IsZero() {
		return ToolPayload{
			Summary:  fmt.Sprintf("Symbol %q not found", args.Symbol),
			Total:    0,
			MaxItems: 0,
			BuildEnvelope: func(_ int) (int, any) {
				return 0, map[string]any{"found": false, "symbol": args.Symbol}
			},
		}, nil
	}

	relFile := h.formatter.StripRepoPath(target.File)
	repoRoot := ""
	if h.formatter != nil {
		repoRoot = strings.TrimSpace(h.formatter.cfg.RepoRoot)
	}
	if repoRoot == "" || relFile == "" {
		return ToolPayload{
			Summary:  fmt.Sprintf("Source file unavailable for %s", target.QName),
			Total:    0,
			MaxItems: 0,
			BuildEnvelope: func(_ int) (int, any) {
				return 0, map[string]any{"found": false, "symbol": h.toSymbolSummary(target), "file": relFile}
			},
		}, nil
	}

	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return ToolPayload{}, err
	}
	absPath := filepath.Clean(filepath.Join(absRoot, filepath.FromSlash(relFile)))
	relCheck, relErr := filepath.Rel(absRoot, absPath)
	if relErr != nil || strings.HasPrefix(relCheck, "..") {
		return ToolPayload{}, fmt.Errorf("%w: symbol file outside repository root", ErrInvalidArgs)
	}

	rawBytes, err := os.ReadFile(absPath)
	if err != nil {
		return ToolPayload{
			Summary:  fmt.Sprintf("Unable to read %s: %v", relFile, err),
			Total:    0,
			MaxItems: 0,
			BuildEnvelope: func(_ int) (int, any) {
				return 0, map[string]any{"found": false, "symbol": h.toSymbolSummary(target), "file": relFile}
			},
		}, nil
	}

	allLines := strings.Split(strings.ReplaceAll(string(rawBytes), "\r\n", "\n"), "\n")
	start := int(target.StartLine)
	if start < 1 {
		start = 1
	}
	end := int(target.EndLine)
	if end < start {
		end = start
	}
	winStart := start - ctxLines
	if winStart < 1 {
		winStart = 1
	}
	winEnd := end + ctxLines
	if winEnd > len(allLines) {
		winEnd = len(allLines)
	}

	preTruncated := false
	if winEnd-winStart+1 > maxLines {
		winEnd = winStart + maxLines - 1
		preTruncated = true
	}

	var numbered []sourceLine
	var plainLines []string
	for ln := winStart; ln <= winEnd && ln <= len(allLines); ln++ {
		txt := allLines[ln-1]
		numbered = append(numbered, sourceLine{Line: uint32(ln), Text: txt})
		plainLines = append(plainLines, txt)
	}

	symSummary := h.toSymbolSummary(target)
	return ToolPayload{
		Summary:      fmt.Sprintf("Source for %s (%s:%d-%d, %d line(s))", target.QName, relFile, winStart, winEnd, len(numbered)),
		Total:        len(numbered),
		MaxItems:     len(numbered),
		PreTruncated: preTruncated,
		BuildEnvelope: func(n int) (int, any) {
			n = min(n, len(numbered))
			actualEnd := winStart
			if n > 0 {
				actualEnd = int(numbered[n-1].Line)
			}
			return n, map[string]any{
				"found":      true,
				"symbol":     symSummary,
				"file":       relFile,
				"start_line": winStart,
				"end_line":   actualEnd,
				"source":     strings.Join(plainLines[:n], "\n"),
				"lines":      numbered[:n],
			}
		},
	}, nil
}

// maxReasonGroups caps the reason summary, which the token budget cannot shrink.
const maxReasonGroups = 10

type unresolvedSite struct {
	Caller     string   `json:"caller,omitempty"`
	File       string   `json:"file"`
	Line       uint32   `json:"line"`
	Column     uint16   `json:"column,omitempty"`
	CalleeExpr string   `json:"callee_expr"`
	Status     string   `json:"status"`
	Reason     string   `json:"reason,omitempty"`
	Candidates []string `json:"candidates,omitempty"`
}

type reasonCount struct {
	Status string `json:"status"`
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

func (h *Handler) handleGetUnresolvedSites(v *graph.ReadView, rawArgs json.RawMessage) (ToolPayload, error) {
	var args struct {
		File   string `json:"file"`
		Status string `json:"status"`
		Limit  int    `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return ToolPayload{}, err
	}

	var statuses []graph.CallStatus
	switch strings.ToLower(strings.TrimSpace(args.Status)) {
	case "":
		statuses = []graph.CallStatus{graph.CallStatusUnresolved, graph.CallStatusAmbiguous}
	case "unresolved":
		statuses = []graph.CallStatus{graph.CallStatusUnresolved}
	case "ambiguous":
		statuses = []graph.CallStatus{graph.CallStatusAmbiguous}
	case "external":
		statuses = []graph.CallStatus{graph.CallStatusExternal}
	case "all":
		statuses = []graph.CallStatus{graph.CallStatusUnresolved, graph.CallStatusAmbiguous, graph.CallStatusExternal}
	default:
		return ToolPayload{}, fmt.Errorf("%w: invalid status %q (expected unresolved, ambiguous, external, or all)", ErrInvalidArgs, args.Status)
	}

	file := h.formatter.StripRepoPath(args.File)
	if file != "" && len(v.FileNodes(file)) == 0 {
		return ToolPayload{
			Summary: fmt.Sprintf("File %q is not indexed", file),
			BuildEnvelope: func(_ int) (int, any) {
				return 0, map[string]any{"found": false, "file": file}
			},
		}, nil
	}

	all := v.FilterCallSites(graph.CallSiteQuery{File: file, Statuses: statuses})

	groups := make(map[reasonCount]int)
	for _, s := range all {
		groups[reasonCount{Status: s.Status.String(), Reason: s.Reason}]++
	}
	reasons := make([]reasonCount, 0, len(groups))
	for g, n := range groups {
		g.Count = n
		reasons = append(reasons, g)
	}
	slices.SortFunc(reasons, func(a, b reasonCount) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Status, b.Status), cmp.Compare(a.Reason, b.Reason))
	})
	omittedReasons := max(0, len(reasons)-maxReasonGroups)
	reasons = reasons[:len(reasons)-omittedReasons]

	name := func(uid graph.UID) string {
		n, _ := v.GetNode(uid)
		return n.QName
	}
	capped := all[:min(len(all), clampLimit(args.Limit, defaultToolLimit, maxToolLimit))]
	sites := make([]unresolvedSite, len(capped))
	tiers := make([]graph.ResolutionTier, len(capped))
	for i, s := range capped {
		sites[i] = unresolvedSite{
			Caller:     name(s.Caller),
			File:       h.formatter.StripRepoPath(s.File),
			Line:       s.Line,
			Column:     s.Column,
			CalleeExpr: s.CalleeExpr,
			Status:     s.Status.String(),
			Reason:     s.Reason,
		}
		for _, c := range s.Candidates {
			if q := name(c); q != "" {
				sites[i].Candidates = append(sites[i].Candidates, q)
			}
		}
		tiers[i] = s.Tier
	}

	scope := file
	if scope == "" {
		scope = "the repository"
	}
	return ToolPayload{
		Summary:      fmt.Sprintf("%d call site(s) without a resolved edge in %s", len(all), scope),
		Total:        len(all),
		MaxItems:     len(sites),
		PreTruncated: len(sites) < len(all),
		ItemTiers:    tiers,
		BuildEnvelope: func(n int) (int, any) {
			n = min(n, len(sites))
			env := map[string]any{
				"found":   true,
				"reasons": reasons,
				"sites":   sites[:n],
			}
			if file != "" {
				env["file"] = file
			}
			if omittedReasons > 0 {
				env["omitted_reason_groups"] = omittedReasons
			}
			return n, env
		},
	}, nil
}
