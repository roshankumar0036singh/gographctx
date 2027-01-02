package pipeline

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/roshankumar0036singh/gographctx/internal/config"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
)

// SyntaxErrorFile is a source file that did not parse cleanly.
type SyntaxErrorFile struct {
	File   string `json:"file"`
	Errors int    `json:"errors"` // the parsers stop collecting at 16 per file
	First  string `json:"first"`
}

// FindSyntaxErrors parses every discovered file without touching the index and
// returns the number checked plus the failing files, most errors first.
func FindSyntaxErrors(ctx context.Context, repoRoot string, cfg config.Config) (int, []SyntaxErrorFile, error) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		return 0, nil, fmt.Errorf("init tree-sitter manager: %w", err)
	}
	defer mgr.Close()
	preg, err := DefaultParserRegistry(mgr)
	if err != nil {
		return 0, nil, fmt.Errorf("init parser registry: %w", err)
	}
	disc, err := DiscoverFiles(ctx, repoRoot, cfg, preg)
	if err != nil {
		return 0, nil, err
	}

	workers := min(cfg.Workers, 4) // same memory cap as indexing
	if workers <= 0 {
		workers = 4
	}
	inputs, _ := readDiscoveredFileInputs(ctx, disc.Files, workers)
	coord, err := parser.NewCoordinator(preg, parser.CoordinatorConfig{Workers: workers, DeterministicSort: true})
	if err != nil {
		return 0, nil, err
	}
	batch, err := coord.ParseFiles(ctx, inputs)
	if err != nil {
		return 0, nil, err
	}

	var bad []SyntaxErrorFile
	for _, pf := range batch.Files {
		if !pf.HasSyntaxErrors && len(pf.ParseErrors) == 0 {
			continue
		}
		f := SyntaxErrorFile{File: pf.Path, Errors: max(len(pf.ParseErrors), 1)}
		if len(pf.ParseErrors) > 0 {
			f.First = pf.ParseErrors[0]
		}
		bad = append(bad, f)
	}
	for _, fe := range batch.Errors {
		bad = append(bad, SyntaxErrorFile{File: fe.Path, Errors: 1, First: fe.Error()})
	}
	slices.SortFunc(bad, func(a, b SyntaxErrorFile) int {
		return cmp.Or(cmp.Compare(b.Errors, a.Errors), cmp.Compare(a.File, b.File))
	})
	return len(inputs), bad, nil
}
