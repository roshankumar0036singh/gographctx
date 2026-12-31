package lang

import (
	"slices"
	"strings"

	"github.com/odvcencio/gotreesitter"
)

// JavaStreamQualifier prefixes a call made on an untyped lambda parameter in a
// stream or collection chain. The rest is "source|step|step", where source is the
// collection variable and each step is how one map() changes the element type:
// "getX" or "Type.getX" for a method on the element, "=Type" for a new object.
// A bare prefix means the element type cannot be known.
const JavaStreamQualifier = "stream:"

// elementLambdaOps pass the stream element to their lambda.
var elementLambdaOps = []string{"filter", "map", "forEach", "forEachOrdered", "anyMatch", "allMatch", "noneMatch", "peek", "takeWhile", "dropWhile", "removeIf", "mapToInt", "mapToLong", "mapToDouble", "flatMap"}

// sameElementOps leave the element type unchanged.
var sameElementOps = []string{"filter", "peek", "sorted", "distinct", "limit", "skip", "takeWhile", "dropWhile", "parallel", "sequential", "unordered"}

// javaStreamQualifier returns the qualifier for a call whose receiver is recv,
// or "" when recv is not an inferred lambda parameter of a chain like this.
func (e *javaExtractor) javaStreamQualifier(call *gotreesitter.Node, recv string) string {
	for n := call.Parent(); n != nil; n = n.Parent() {
		if n.Type(e.lang) != "lambda_expression" {
			continue
		}
		param, only := e.lambdaParam(n, recv)
		if !param {
			continue
		}
		args := n.Parent()
		if !only || args == nil || args.Type(e.lang) != "argument_list" {
			return ""
		}
		op := args.Parent()
		if op == nil || op.Type(e.lang) != "method_invocation" || !slices.Contains(elementLambdaOps, e.field(op, "name")) {
			return ""
		}
		return JavaStreamQualifier + e.streamSteps(op)
	}
	return ""
}

func (e *javaExtractor) field(n *gotreesitter.Node, name string) string {
	if c := n.ChildByFieldName(name, e.lang); c != nil {
		return strings.TrimSpace(c.Text(e.src))
	}
	return ""
}

// lambdaParam reports whether name is an untyped parameter of the lambda, and
// whether it is the only one.
func (e *javaExtractor) lambdaParam(lambda *gotreesitter.Node, name string) (declared, only bool) {
	params := lambda.ChildByFieldName("parameters", e.lang)
	if params == nil {
		return false, false
	}
	switch params.Type(e.lang) {
	case "identifier":
		return strings.TrimSpace(params.Text(e.src)) == name, true
	case "inferred_parameters":
		for i := 0; i < params.NamedChildCount(); i++ {
			if strings.TrimSpace(params.NamedChild(i).Text(e.src)) == name {
				return true, params.NamedChildCount() == 1
			}
		}
	}
	return false, false
}

// streamSteps walks from op back to the source collection. It returns "" when the
// chain has a step whose element type cannot be followed.
func (e *javaExtractor) streamSteps(op *gotreesitter.Node) string {
	var steps []string
	cur := op.ChildByFieldName("object", e.lang)
	for cur != nil && cur.Type(e.lang) == "method_invocation" {
		name := e.field(cur, "name")
		next := cur.ChildByFieldName("object", e.lang)
		switch {
		case (name == "stream" || name == "parallelStream") && next != nil && next.Type(e.lang) != "method_invocation":
			slices.Reverse(steps)
			return strings.Join(append([]string{CollapseWhitespace(next.Text(e.src))}, steps...), "|")
		case name == "map":
			step := e.mapStep(cur.ChildByFieldName("arguments", e.lang))
			if step == "" {
				return ""
			}
			steps = append(steps, step)
		case !slices.Contains(sameElementOps, name):
			return ""
		}
		cur = next
	}
	// No stream(): only Iterable.forEach and Collection.removeIf apply directly.
	if name := e.field(op, "name"); cur == nil || len(steps) > 0 || (name != "forEach" && name != "removeIf") {
		return ""
	}
	return CollapseWhitespace(cur.Text(e.src))
}

func (e *javaExtractor) mapStep(args *gotreesitter.Node) string {
	if args == nil || args.NamedChildCount() != 1 {
		return ""
	}
	fn := args.NamedChild(0)
	switch fn.Type(e.lang) {
	case "method_reference":
		owner, method, ok := strings.Cut(CollapseWhitespace(fn.Text(e.src)), "::")
		if !ok {
			return ""
		}
		if method == "new" {
			return "=" + owner
		}
		return owner + "." + method
	case "lambda_expression":
		body := fn.ChildByFieldName("body", e.lang)
		if body == nil {
			return ""
		}
		if body.Type(e.lang) == "object_creation_expression" {
			return "=" + stripJavaGenerics(e.field(body, "type"))
		}
		object := e.field(body, "object")
		if declared, only := e.lambdaParam(fn, object); body.Type(e.lang) == "method_invocation" && declared && only {
			return e.field(body, "name")
		}
	}
	return ""
}
