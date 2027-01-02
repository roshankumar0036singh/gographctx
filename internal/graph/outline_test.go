package graph

import (
	"slices"
	"testing"
)

func TestEnclosingSymbols(t *testing.T) {
	sym := func(kind NodeKind, qname string, start, end uint32) Node {
		return Node{Kind: kind, Name: qname, QName: qname, StartLine: start, EndLine: end}
	}
	tests := []struct {
		name  string
		nodes []Node
		want  []int
	}{
		{"file, module and external nodes stay out", []Node{
			sym(KindFile, "a", 0, 0),
			sym(KindModule, "a::m", 0, 0),
			sym(KindExternal, "a::m::x", 0, 0),
			sym(KindFunction, "a::m::x::F", 3, 4),
		}, []int{-1, -1, -1, -1}},
		{"method declared before and outside its type", []Node{
			sym(KindFunction, "p::T::Early", 1, 2),
			sym(KindStruct, "p::T", 4, 6),
			sym(KindFunction, "p::T::Late", 8, 9),
		}, []int{1, -1, 1}},
		{"type declared elsewhere", []Node{
			sym(KindFunction, "p::Other::M", 1, 2),
		}, []int{-1}},
		{"nested types and local functions", []Node{
			sym(KindClass, "a::Outer", 1, 9),
			sym(KindClass, "a::Outer::Inner", 2, 4),
			sym(KindFunction, "a::Outer::Inner::deep", 3, 4),
			sym(KindFunction, "a::Outer::m", 5, 9),
			sym(KindFunction, "a::Outer::m::local", 6, 7),
		}, []int{-1, 0, 1, 0, 3}},
		{"a scope without a node is skipped", []Node{
			sym(KindClass, "a::C", 1, 9),
			sym(KindFunction, "a::C::<anon>::f", 3, 4),
		}, []int{-1, 0}},
		{"reopened type", []Node{
			sym(KindClass, "a::Foo", 1, 3),
			sym(KindFunction, "a::Foo::one", 2, 2),
			sym(KindClass, "a::Foo", 5, 7),
			sym(KindFunction, "a::Foo::two", 6, 6),
		}, []int{-1, 0, -1, 2}},
		{"smallest surrounding declaration", []Node{
			sym(KindFunction, "a::f", 1, 9),
			sym(KindFunction, "a::f", 2, 5),
			sym(KindFunction, "a::f::g", 3, 4),
		}, []int{-1, -1, 1}},
		{"type before a function of the same name", []Node{
			sym(KindFunction, "p::T", 1, 1),
			sym(KindStruct, "p::T", 3, 4),
			sym(KindFunction, "p::T::M", 6, 7),
		}, []int{-1, -1, 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := EnclosingSymbols(tt.nodes); !slices.Equal(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}
