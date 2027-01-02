package graph

import "strings"

// EnclosingSymbols returns, for each node of one file, the index in nodes of the
// symbol that directly encloses it, or -1 if there is none.
//
// It goes by qualified name, so a method finds its type even when it is declared
// outside of it (Go methods, Rust impl blocks). A type can be declared several
// times in one file (reopened Ruby classes, C# partials). CONTAINS edges link all
// methods to the last of them, so here the line range decides.
func EnclosingSymbols(nodes []Node) []int {
	byQName := make(map[string][]int, len(nodes))
	for i, n := range nodes {
		switch n.Kind {
		case KindFile, KindModule, KindExternal:
		default:
			byQName[n.QName] = append(byQName[n.QName], i)
		}
	}
	parents := make([]int, len(nodes))
	for i, n := range nodes {
		parents[i] = -1
		switch n.Kind {
		case KindFile, KindModule, KindExternal:
			continue
		}
		// Every step shortens the name, so parents can't form a cycle.
		for scope := n.QName; parents[i] < 0; {
			idx := strings.LastIndex(scope, "::")
			if idx <= 0 {
				break
			}
			scope = scope[:idx]
			parents[i] = bestEncloser(nodes, byQName[scope], n)
		}
	}
	return parents
}

// bestEncloser picks the declaration that surrounds n, the smallest one first.
// Without one it takes the first type, or else the first candidate.
func bestEncloser(nodes []Node, candidates []int, n Node) int {
	best := -1
	for _, c := range candidates {
		if best < 0 || betterEncloser(nodes[c], nodes[best], n) {
			best = c
		}
	}
	return best
}

func betterEncloser(a, b, n Node) bool {
	aAround, bAround := surrounds(a, n), surrounds(b, n)
	if aAround != bAround {
		return aAround
	}
	if aAround {
		if aSize, bSize := a.EndLine-a.StartLine, b.EndLine-b.StartLine; aSize != bSize {
			return aSize < bSize
		}
	}
	return isTypeKind(a.Kind) && !isTypeKind(b.Kind)
}

func surrounds(outer, inner Node) bool {
	return outer.StartLine <= inner.StartLine && inner.EndLine <= outer.EndLine
}

func isTypeKind(k NodeKind) bool {
	return k == KindClass || k == KindStruct || k == KindInterface || k == KindEnum
}
