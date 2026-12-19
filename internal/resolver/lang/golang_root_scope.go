package lang

import (
	"path"
	"strings"
)

// goRootPackage maps the module root directory to the parser's package scope.
// Only non-test Go files in that directory are evidence of the imported package.
func goRootPackage(packages map[string][]string) (pkg, file string) {
	for name, files := range packages {
		if name == "" {
			continue
		}
		for _, f := range files {
			normalized := strings.ReplaceAll(strings.TrimSpace(f), "\\", "/")
			if path.Dir(normalized) != "." || path.Ext(normalized) != ".go" || strings.HasSuffix(normalized, "_test.go") {
				continue
			}
			if pkg != "" && pkg != name {
				return "", ""
			}
			pkg = name
			if file == "" || f < file {
				file = f
			}
		}
	}
	return pkg, file
}
