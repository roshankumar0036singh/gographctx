package lang_test

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	parserlang "github.com/roshankumar0036singh/gographctx/internal/parser/lang"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
	resolverlang "github.com/roshankumar0036singh/gographctx/internal/resolver/lang"
)

// resolveElixir parses and resolves a set of files. Calls are keyed by
// "Caller>callee@line" with module names free of their directory scope.
func resolveElixir(t *testing.T, sources map[string]string) (calls map[string]string, links []string) {
	t.Helper()
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	p, err := parserlang.NewElixirParser(mgr)
	if err != nil {
		t.Fatalf("NewElixirParser: %v", err)
	}

	g := graph.New()
	var files []*parser.ParsedFile
	for path, src := range sources {
		pf, err := p.Parse(context.Background(), path, []byte(src))
		if err != nil || pf.HasSyntaxErrors {
			t.Fatalf("Parse(%s): err=%v syntax=%v", path, err, pf.ParseErrors)
		}
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatalf("AddParsedFileToGraph(%s): %v", path, err)
		}
		files = append(files, pf)
	}

	reg := resolver.NewRegistry()
	reg.MustRegister(resolverlang.NewElixirResolver())
	short := func(qname string) string {
		if _, rest, ok := strings.Cut(qname, "::"); ok {
			return rest
		}
		return qname
	}
	calls = map[string]string{}
	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v}
		for _, pf := range files {
			fr, err := reg.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatalf("ResolveFile(%s): %v", pf.Path, err)
			}
			for _, c := range fr.Resolved {
				if err := c.Validate(); err != nil {
					t.Errorf("invalid resolved call: %v", err)
				}
				target, ok := v.GetNode(c.TargetUID)
				if !ok {
					t.Errorf("target %s is not in the graph", c.TargetQName)
				}
				key := short(c.CallerQName) + ">" + target.Name + "@" + strconv.Itoa(int(c.Line))
				calls[key] = c.Tier.String() + " " + short(c.TargetQName) + "/" + strconv.Itoa(len(target.Params))
			}
			for _, u := range fr.Unresolved {
				if err := u.Validate(); err != nil {
					t.Errorf("invalid unresolved call: %v", err)
				}
				callee := u.CalleeExpr[strings.LastIndex(u.CalleeExpr, ".")+1:]
				calls[short(u.CallerQName)+">"+callee+"@"+strconv.Itoa(int(u.Line))] = u.Status.String()
			}
			for _, l := range fr.Links {
				if err := l.Validate(); err != nil {
					t.Errorf("invalid link: %v", err)
				}
				links = append(links, short(l.SourceQName)+" "+l.Kind.String()+" "+short(l.TargetQName))
			}
		}
	})
	slices.Sort(links)
	return calls, links
}

func checkElixirCalls(t *testing.T, calls, want map[string]string) {
	t.Helper()
	for key, expected := range want {
		if calls[key] != expected {
			t.Errorf("call %s = %q, want %q", key, calls[key], expected)
		}
	}
	if t.Failed() {
		t.Logf("all calls: %v", calls)
	}
}

func TestElixirResolverPhoenixControllerAndContext(t *testing.T) {
	calls, links := resolveElixir(t, map[string]string{
		"lib/my_app/accounts.ex": `defmodule MyApp.Accounts do
  alias MyApp.Repo
  alias MyApp.Accounts.User

  def get_user!(id, opts \\ []), do: Repo.get!(User, id, opts)

  def create_user(attrs \\ %{}) do
    %User{}
    |> User.changeset(attrs)
    |> Repo.insert()
  end
end
`,
		"lib/my_app/accounts/user.ex": `defmodule MyApp.Accounts.User do
  import Ecto.Changeset

  def changeset(user, attrs) do
    user
    |> cast(attrs, [:name])
    |> check()
  end

  defp check(changeset), do: changeset
end
`,
		"lib/my_app/repo.ex": `defmodule MyApp.Repo do
  use Ecto.Repo, otp_app: :my_app
end
`,
		"lib/my_app_web.ex": `defmodule MyAppWeb do
  defmacro __using__(which), do: apply(__MODULE__, which, [])
end
`,
		"lib/my_app_web/helpers.ex": `defmodule MyAppWeb.Helpers do
  def respond(conn, data), do: json(conn, data)
end
`,
		"lib/my_app_web/controllers/user_controller.ex": `defmodule MyAppWeb.UserController do
  use MyAppWeb, :controller
  alias MyApp.Accounts
  import MyAppWeb.Helpers, only: [respond: 2]

  def show(conn, %{"id" => id}) do
    user = Accounts.get_user!(id)
    conn
    |> respond(user)
  end

  def create(conn, %{"user" => params}) do
    case Accounts.create_user(params) do
      {:ok, user} -> respond(conn, user)
      _ -> fail(conn)
    end
  end

  defp fail(conn), do: send_resp(conn, 422, "")
end
`,
	})

	checkElixirCalls(t, calls, map[string]string{
		"MyAppWeb.UserController::show>get_user!@7":      "qualified import MyApp.Accounts::get_user!/2",
		"MyAppWeb.UserController::show>respond@9":        "qualified import MyAppWeb.Helpers::respond/2",
		"MyAppWeb.UserController::create>create_user@13": "qualified import MyApp.Accounts::create_user/1",
		"MyAppWeb.UserController::create>respond@14":     "qualified import MyAppWeb.Helpers::respond/2",
		"MyAppWeb.UserController::create>fail@15":        "local definition MyAppWeb.UserController::fail/1",
		"MyAppWeb.UserController::fail>send_resp@19":     "unresolved",
		"MyApp.Accounts::create_user>changeset@9":        "qualified import MyApp.Accounts.User::changeset/2",
		"MyApp.Accounts::create_user>insert@10":          "unresolved", // generated by `use Ecto.Repo`
		"MyApp.Accounts::get_user!>get!@5":               "unresolved",
		"MyApp.Accounts.User::changeset>cast@6":          "unresolved",
		"MyApp.Accounts.User::changeset>check@7":         "local definition MyApp.Accounts.User::check/1",
		"MyAppWeb::__using__>apply@2":                    "external",
	})
	if want := []string{"MyAppWeb.UserController INHERITS MyAppWeb"}; !slices.Equal(links, want) {
		t.Errorf("links = %v, want %v", links, want)
	}
}

func TestElixirResolverAliasImportAndArityRules(t *testing.T) {
	calls, links := resolveElixir(t, map[string]string{
		"lib/shapes.ex": `defmodule Geo.Shapes.Circle do
  def area(radius), do: radius
  def area(radius, scale), do: radius * scale
  defp secret, do: :ok
  def pad(a, b \\ 0), do: a + b
end

defmodule Geo.Shapes.Square do
  def area(side), do: side
end

defprotocol Geo.Size do
  def size(value)
end

defimpl Geo.Size, for: Geo.Shapes.Circle do
  def size(circle), do: circle
end
`,
		"lib/client.ex": `defmodule Geo.Client do
  alias Geo.Shapes.{Circle, Square}
  alias Geo.Shapes, as: S
  alias S.Circle, as: Round

  def run(mod, x) do
    Circle.area(x)
    Circle.area(x, 2)
    Circle.area(x, 2, 3)
    Circle.secret()
    Square.area(x)
    S.Square.area(x)
    Round.pad(x)
    Elixir.Geo.Size.size(x)
    Enum.map(x, &Circle.area/1)
    :lists.reverse(x)
    mod.area(x)
    __MODULE__.helper(x)
    helper(x)
    Inner.ping()
    is_nil(x)
  end

  def helper(x), do: x

  defmodule Inner do
    def ping, do: helper(1)
  end

  def later, do: Inner.ping()
end
`,
		"lib/scopes.ex": `defmodule Geo.First do
  alias Geo.Shapes.Circle, as: Shape
  import Geo.Shapes.Circle

  def a, do: Shape.area(pad(1))
end

defmodule Geo.Second do
  alias Geo.Shapes.Square, as: Shape
  import Geo.Shapes.Square

  def b, do: Shape.area(area(1))
  def c, do: pad(1)
end
`,
		"lib/dup_a.ex":    "defmodule Geo.Dup do\n  def go, do: :a\nend\n",
		"test/dup_b.ex":   "defmodule Geo.Dup do\n  def go, do: :b\nend\n",
		"lib/uses_dup.ex": "defmodule Geo.UsesDup do\n  def run, do: Geo.Dup.go()\nend\n",
	})

	checkElixirCalls(t, calls, map[string]string{
		"Geo.Client::run>area@7":           "qualified import Geo.Shapes.Circle::area/1",
		"Geo.Client::run>area@8":           "qualified import Geo.Shapes.Circle::area/2",
		"Geo.Client::run>area@9":           "unresolved", // no area/3
		"Geo.Client::run>secret@10":        "unresolved", // private
		"Geo.Client::run>area@11":          "qualified import Geo.Shapes.Square::area/1",
		"Geo.Client::run>area@12":          "qualified import Geo.Shapes.Square::area/1",
		"Geo.Client::run>pad@13":           "qualified import Geo.Shapes.Circle::pad/2",
		"Geo.Client::run>size@14":          "qualified import Geo.Size::size/1",
		"Geo.Client::run>area@15":          "qualified import Geo.Shapes.Circle::area/1",
		"Geo.Client::run>reverse@16":       "external",
		"Geo.Client::run>area@17":          "unresolved", // variable module
		"Geo.Client::run>helper@18":        "self receiver Geo.Client::helper/1",
		"Geo.Client::run>helper@19":        "local definition Geo.Client::helper/1",
		"Geo.Client::run>ping@20":          "external", // before the nested defmodule, Inner is not yet an alias
		"Geo.Client::later>ping@30":        "qualified import Geo.Client.Inner::ping/0",
		"Geo.Client::run>is_nil@21":        "external",
		"Geo.Client.Inner::ping>helper@27": "unresolved", // parent functions are not in scope
		"Geo.First::a>area@5":              "qualified import Geo.Shapes.Circle::area/1",
		"Geo.First::a>pad@5":               "qualified import Geo.Shapes.Circle::pad/2",
		"Geo.Second::b>area@12":            "qualified import Geo.Shapes.Square::area/1",
		"Geo.Second::c>pad@13":             "unresolved", // First's import is out of scope
		"Geo.UsesDup::run>go@2":            "ambiguous",
	})
	if want := []string{"Geo.Size.Geo.Shapes.Circle IMPLEMENTS Geo.Size"}; !slices.Equal(links, want) {
		t.Errorf("links = %v, want %v", links, want)
	}
}
