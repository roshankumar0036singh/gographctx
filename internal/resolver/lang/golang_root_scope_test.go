package lang

import "testing"

func TestGoRootPackage(t *testing.T) {
	cases := []struct {
		name      string
		packages  map[string][]string
		pkg, file string
	}{
		{"root package", map[string][]string{"cobra": {"command.go", "cobra.go", "doc/helper.go"}}, "cobra", "cobra.go"},
		{"different module basename", map[string][]string{"actual": {"root.go"}, "module": {"sub/module.go"}}, "actual", "root.go"},
		{"external test ignored", map[string][]string{"cobra": {"command.go"}, "cobra_test": {"command_test.go"}}, "cobra", "command.go"},
		{"subdirectory ignored", map[string][]string{"cobra": {"doc/command.go"}}, "", ""},
		{"test only ignored", map[string][]string{"cobra": {"command_test.go"}}, "", ""},
		{"non Go ignored", map[string][]string{"other": {"index.ts"}, "cobra": {"command.go"}}, "cobra", "command.go"},
		{"ambiguity abstains", map[string][]string{"first": {"a.go"}, "second": {"b.go"}}, "", ""},
		{"windows path", map[string][]string{"wrong": {"doc\\command.go"}, "actual": {".\\root.go"}}, "actual", ".\\root.go"},
		{"empty", nil, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, f := goRootPackage(c.packages)
			if p != c.pkg || f != c.file {
				t.Fatalf("got %q %q, want %q %q", p, f, c.pkg, c.file)
			}
		})
	}
}
