package bench

import "testing"

func TestParseSCIPSymbolShortNameRubyAndCSharp(t *testing.T) {
	cases := []struct {
		sym  string
		want string
	}{
		{"scip-python pypi app 1.0 `app.helpers`/clean_input().", "clean_input"},
		{"scip-ruby gem sinatra 4.0 Sinatra/Base#run!().", "run!"},
		{"scip-ruby gem sinatra 4.0 Sinatra/Base#valid?().", "valid?"},
		{"scip-dotnet nuget CsvHelper 33.0 CsvHelper/CsvReader#GetRecord().", "GetRecord"},
		{"scip-dotnet nuget CsvHelper 33.0 CsvHelper/CsvReader#GetRecord(+1).", "GetRecord"},
	}
	for _, tc := range cases {
		if got := ParseSCIPSymbolShortName(tc.sym); got != tc.want {
			t.Errorf("ParseSCIPSymbolShortName(%q) = %q, want %q", tc.sym, got, tc.want)
		}
		if !isSCIPMethodSymbol(tc.sym) {
			t.Errorf("isSCIPMethodSymbol(%q) = false, want true", tc.sym)
		}
	}
}

func TestExtractCallEdgesFromSCIPRubyAndCSharp(t *testing.T) {
	idx := SCIPIndex{
		Documents: []SCIPDocument{
			{
				RelativePath: "lib/sinatra/base.rb",
				Language:     "ruby",
				Occurrences: []SCIPOccurrence{
					{
						Range:          []int32{10, 4, 10, 8},
						EnclosingRange: []int32{10, 2, 14, 5},
						Symbol:         "scip-ruby gem sinatra 4.0 Sinatra/Base#run!().",
						SymbolRoles:    SCIPRoleDefinition,
					},
					{
						Range:       []int32{11, 6, 11, 12},
						Symbol:      "scip-ruby gem sinatra 4.0 Sinatra/Base#valid?().",
						SymbolRoles: 0,
					},
					{
						Range:          []int32{16, 4, 16, 10},
						EnclosingRange: []int32{16, 2, 18, 5},
						Symbol:         "scip-ruby gem sinatra 4.0 Sinatra/Base#valid?().",
						SymbolRoles:    SCIPRoleDefinition,
					},
				},
			},
			{
				RelativePath: "src/CsvHelper/CsvReader.cs",
				Language:     "csharp",
				Occurrences: []SCIPOccurrence{
					{
						Range:          []int32{20, 8, 20, 17},
						EnclosingRange: []int32{20, 4, 24, 5},
						Symbol:         "scip-dotnet nuget CsvHelper 33.0 CsvHelper/CsvReader#GetRecord().",
						SymbolRoles:    SCIPRoleDefinition,
					},
					{
						Range:       []int32{22, 12, 22, 21},
						Symbol:      "scip-dotnet nuget CsvHelper 33.0 CsvHelper/CsvReader#GetRecord(+1).",
						SymbolRoles: 0,
					},
					{
						Range:          []int32{26, 8, 26, 17},
						EnclosingRange: []int32{26, 4, 28, 5},
						Symbol:         "scip-dotnet nuget CsvHelper 33.0 CsvHelper/CsvReader#GetRecord(+1).",
						SymbolRoles:    SCIPRoleDefinition,
					},
				},
			},
		},
	}

	edges := ExtractCallEdgesFromSCIP(idx)
	if len(edges) != 2 {
		t.Fatalf("ExtractCallEdgesFromSCIP got %d edges, want 2: %+v", len(edges), edges)
	}
	if edges[0].CallerName != "run!" || edges[0].CalleeName != "valid?" {
		t.Errorf("unexpected Ruby edge: %+v", edges[0])
	}
	if edges[1].CallerName != "GetRecord" || edges[1].CalleeName != "GetRecord" {
		t.Errorf("unexpected C# overload edge: %+v", edges[1])
	}
}
