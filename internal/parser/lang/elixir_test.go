package lang

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
)

func parseElixir(t *testing.T, path, src string) *parser.ParsedFile {
	t.Helper()
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	ep, err := RegisterElixir(parser.NewRegistry(), mgr)
	if err != nil {
		t.Fatalf("RegisterElixir: %v", err)
	}
	pf, err := ep.Parse(context.Background(), path, []byte(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if pf.HasErrors() {
		t.Fatalf("unexpected syntax errors: %v", pf.ParseErrors)
	}
	return pf
}

// elixirCalls renders calls as "caller Receiver.name/arity", with a trailing
// "?" for dynamic dispatch.
func elixirCalls(pf *parser.ParsedFile) []string {
	var out []string
	for _, c := range pf.Calls {
		name := c.CalleeName
		if c.ReceiverName != "" {
			name = c.ReceiverName + "." + name
		}
		s := fmt.Sprintf("%s %s/%d", strings.TrimPrefix(c.CallerQName, "lib/app::"), name, c.ArgumentCount)
		if c.IsDynamic {
			s += "?"
		}
		out = append(out, s)
	}
	return out
}

func TestElixirParserMetadata(t *testing.T) {
	if _, err := NewElixirParser(nil); !errors.Is(err, ErrNilTreeSitterManager) {
		t.Fatalf("NewElixirParser(nil) = %v", err)
	}
	var nilParser *ElixirParser
	if _, err := nilParser.Parse(context.Background(), "a.ex", nil); !errors.Is(err, ErrNilTreeSitterManager) {
		t.Fatalf("nil Parse = %v", err)
	}
	if exts := nilParser.Extensions(); !slices.Equal(exts, []string{".ex", ".exs"}) {
		t.Fatalf("Extensions = %v", exts)
	}
}

func TestElixirParserModulesAndDefinitions(t *testing.T) {
	pf := parseElixir(t, "lib/app/users.ex", `defmodule App.Users do
  @moduledoc "Users"
  @spec get(integer, keyword) :: term
  def get(id, opts \\ [])
  def get(0, _opts), do: nil
  def get(id, opts) when is_integer(id) do
    fetch(id, opts)
  end
  def get(id), do: get(id, [])

  defp fetch(%{id: id} = query, [h | t]), do: {id, query, h, t}
  defmacro traced(expr), do: expr
  def zero, do: 0
  defguard is_id(v) when is_integer(v) and v > 0
  def unquote(name)(a), do: a

  defmacro __using__(_) do
    quote do
      def injected, do: helper()
    end
  end

  defmodule Token do
    def sign(x), do: x
  end
end

defprotocol App.Show do
  def show(value)
end

defimpl App.Show, for: App.Users do
  def show(user), do: inspect(user)
end
`)

	var modules []string
	for _, c := range pf.Classes {
		modules = append(modules, fmt.Sprintf("%s %s %s %v", c.Name, c.QName, c.Kind, c.Implements))
	}
	wantModules := []string{
		fmt.Sprintf("Users lib/app::App.Users %s []", graph.KindModule),
		fmt.Sprintf("Token lib/app::App.Users.Token %s []", graph.KindModule),
		fmt.Sprintf("Show lib/app::App.Show %s []", graph.KindInterface),
		fmt.Sprintf("Users lib/app::App.Show.App.Users %s [App.Show]", graph.KindModule),
	}
	if !slices.Equal(modules, wantModules) {
		t.Errorf("modules = %q\nwant %q", modules, wantModules)
	}

	var funcs []string
	for _, f := range pf.Functions {
		funcs = append(funcs, fmt.Sprintf("%s %s %t", strings.TrimPrefix(f.QName, "lib/app::"), f.Signature, f.Exported))
	}
	wantFuncs := []string{
		"App.Users::get def get/2 true",
		"App.Users::get def get/1 true",
		"App.Users::fetch defp fetch/2 false",
		"App.Users::traced defmacro traced/1 true",
		"App.Users::zero def zero/0 true",
		"App.Users::is_id defguard is_id/1 true",
		"App.Users::__using__ defmacro __using__/1 true",
		"App.Users.Token::sign def sign/1 true",
		"App.Show::show def show/1 true",
		"App.Show.App.Users::show def show/1 true",
	}
	if !slices.Equal(funcs, wantFuncs) {
		t.Fatalf("functions = %q\nwant %q", funcs, wantFuncs)
	}

	// Clauses merge, and a default on the head survives the later clauses.
	get := pf.Functions[0]
	if get.StartLine != 4 || get.EndLine != 8 {
		t.Errorf("get/2 lines = %d-%d, want 4-8", get.StartLine, get.EndLine)
	}
	wantParams := []graph.Param{{Name: "id"}, {Name: "opts", Optional: true}}
	if !reflect.DeepEqual(get.Params, wantParams) {
		t.Errorf("get/2 params = %+v", get.Params)
	}
	wantParams = []graph.Param{{Name: "query"}, {Name: "[h | t]"}}
	if !reflect.DeepEqual(pf.Functions[2].Params, wantParams) {
		t.Errorf("fetch/2 params = %+v", pf.Functions[2].Params)
	}
}

func TestElixirParserDirectives(t *testing.T) {
	pf := parseElixir(t, "lib/app/web.ex", `defmodule App.Web do
  alias App.Accounts.User
  alias App.Accounts, as: Acc
  alias App.{Repo, Mailer.Worker}
  alias __MODULE__.Router
  import Ecto.Query, only: [from: 2, where: 3]
  import Plug.Conn
  use Phoenix.Controller, formats: [:html]
  require Logger
  require App.Macros, as: M
end
`)
	want := []parser.ParsedImport{
		{Path: "App.Accounts.User", Alias: "User", Line: 2},
		{Path: "App.Accounts", Alias: "Acc", Line: 3},
		{Path: "App.Repo", Alias: "Repo", Line: 4},
		{Path: "App.Mailer.Worker", Alias: "Worker", Line: 4},
		{Path: "App.Web.Router", Alias: "Router", Line: 5},
		{Path: "Ecto.Query", Names: []string{"from", "where"}, Line: 6},
		{Path: "Plug.Conn", IsWildcard: true, Line: 7},
		{Path: "Phoenix.Controller", Line: 8},
		{Path: "App.Macros", Alias: "M", Line: 10},
	}
	if !reflect.DeepEqual(pf.Imports, want) {
		t.Errorf("imports = %+v\nwant %+v", pf.Imports, want)
	}
	if got := pf.Classes[0].Bases; !slices.Equal(got, []string{"Phoenix.Controller"}) {
		t.Errorf("bases = %v", got)
	}
	if len(pf.Calls) != 0 {
		t.Errorf("directives recorded as calls: %v", elixirCalls(pf))
	}
}

func TestElixirParserQuotedDefinitions(t *testing.T) {
	pf := parseElixir(t, "lib/app/q.ex", `defmodule Q do
  defmacro __using__(_) do
    quote do
      def injected(x), do: helper(x)
    end
  end
end
`)
	if len(pf.Functions) != 1 {
		t.Errorf("functions = %+v", pf.Functions)
	}
	if got, want := elixirCalls(pf), []string{"Q::__using__ helper/1"}; !slices.Equal(got, want) {
		t.Errorf("calls = %q, want %q", got, want)
	}
}

func TestElixirParserPipesAndCalls(t *testing.T) {
	pf := parseElixir(t, "lib/app/flow.ex", `defmodule Flow do
  def run(x, conn) do
    x
    |> Foo.bar()
    |> Baz.qux(1)
    |> local
    |> String.trim
    |> conn.assigns.handler.()
    |> case do
      nil -> missing()
      v -> v
    end

    Enum.map(x, &helper/1)
    Enum.map(x, &Foo.cast/2)
    Enum.map(x, &Foo.wrap(&1, :a))
    :erlang.now()
    __MODULE__.run(1, 2)
    conn.assigns.user
    conn.mod.call(x)
    fun.(x)
    Map.get x, :a
    with {:ok, z} <- fetch(x), do: z
  end

  defdelegate size(map), to: Map
  defdelegate count(map), to: Map, as: :size
end
`)
	want := []string{
		"Flow::run Foo.bar/1",
		"Flow::run Baz.qux/2",
		"Flow::run local/1",
		"Flow::run String.trim/1",
		"Flow::run missing/0",
		"Flow::run Enum.map/2",
		"Flow::run helper/1",
		"Flow::run Enum.map/2",
		"Flow::run Foo.cast/2",
		"Flow::run Enum.map/2",
		"Flow::run Foo.wrap/2",
		"Flow::run :erlang.now/0",
		"Flow::run Flow.run/2",
		"Flow::run conn.mod.call/1?",
		"Flow::run fun/1?",
		"Flow::run Map.get/2",
		"Flow::run fetch/1",
		"Flow::size Map.size/1",
		"Flow::count Map.size/1",
	}
	if got := elixirCalls(pf); !slices.Equal(got, want) {
		t.Errorf("calls =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
