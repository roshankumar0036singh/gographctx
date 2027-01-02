package main

import (
	"strings"

	"github.com/roshankumar0036singh/gographctx/internal/mcp"
)

// queryPath turns an absolute Windows path typed for --file or --target into
// the repo-relative form stored in the index. Everything else (relative paths,
// package and symbol names, paths outside the repo) is returned unchanged.
func queryPath(repoRoot, raw string) string {
	p := trimExtendedPrefix(strings.TrimSpace(raw))
	if !isWindowsAbs(p) {
		return raw
	}
	rel := mcp.StripRepoPath(trimExtendedPrefix(repoRoot), p)
	if rel == mcp.StripRepoPath("", p) {
		return raw // nothing was stripped, so the path is outside the repo
	}
	return rel
}

// trimExtendedPrefix removes the Windows \\?\ long-path prefix.
func trimExtendedPrefix(p string) string {
	rest, ok := strings.CutPrefix(p, `\\?\`)
	if !ok {
		return p
	}
	if share, ok := strings.CutPrefix(rest, `UNC\`); ok {
		return `\\` + share
	}
	return rest
}

// isWindowsAbs reports whether p is a drive (C:\ or C:/) or UNC path. It does
// not depend on the host OS, unlike filepath.IsAbs.
func isWindowsAbs(p string) bool {
	if strings.HasPrefix(p, `\\`) {
		return true
	}
	if len(p) < 3 || p[1] != ':' || (p[2] != '\\' && p[2] != '/') {
		return false
	}
	drive := p[0] | 0x20
	return drive >= 'a' && drive <= 'z'
}
