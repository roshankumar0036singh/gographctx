package lang

import (
	"regexp"
	"slices"
	"strings"

	"github.com/odvcencio/gotreesitter"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
)

// PythonDependsQualifier marks a call edge that FastAPI makes, not the function body.
const PythonDependsQualifier = "fastapi.Depends"

var pythonDependsRe = regexp.MustCompile(`\bDepends\(\s*([A-Za-z_]\w*(?:\.[A-Za-z_]\w*)*)\s*[,)]`)

// recordFastAPIDepends records `Depends(fn)` in a function's parameters or route
// decorator as a call from that function to fn. It only applies when Depends is
// imported from fastapi, so look-alikes stay unresolved.
func (e *pythonExtractor) recordFastAPIDepends(fnNode *gotreesitter.Node, decorators []string, qname string) {
	fromFastAPI := slices.ContainsFunc(e.out.Imports, func(imp parser.ParsedImport) bool {
		return imp.Path == "fastapi" && slices.Contains(imp.Names, "Depends")
	})
	params := fnNode.ChildByFieldName("parameters", e.lang)
	if !fromFastAPI || params == nil {
		return
	}
	text := params.Text(e.src) + "\n" + strings.Join(decorators, "\n")
	for _, m := range pythonDependsRe.FindAllStringSubmatch(text, -1) {
		call := parser.ParsedCall{
			CallerQName: qname,
			CalleeName:  m[1],
			Qualifier:   PythonDependsQualifier,
			Line:        NodeStartLine(fnNode),
		}
		if i := strings.LastIndex(m[1], "."); i >= 0 {
			call.ReceiverName, call.CalleeName, call.IsMethodCall = m[1][:i], m[1][i+1:], true
		}
		e.out.Calls = append(e.out.Calls, call)
	}
}
