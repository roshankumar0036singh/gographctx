package lang_test

import (
	"context"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/parser"
	parserlang "github.com/roshankumar0036singh/gographctx/internal/parser/lang"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
)

func parseRubyForTest(t *testing.T, path, src string) *parser.ParsedFile {
	t.Helper()
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { mgr.Close() })
	p, err := parserlang.NewRubyParser(mgr)
	if err != nil {
		t.Fatalf("NewRubyParser: %v", err)
	}
	pf, err := p.Parse(context.Background(), path, []byte(src))
	if err != nil {
		t.Fatalf("Parse(%s): %v", path, err)
	}
	return pf
}

func TestRubyResolverDelegateAndFilterCallbacks(t *testing.T) {
	controller := parseRubyForTest(t, "app/controllers/users_controller.rb", `class UsersController
  before_action :require_auth, only: [:index]
  after_action :log_visit

  def index
    u = User.new
    u.name
  end

  def require_auth
  end

  def log_visit
  end

  def dyn(obj)
    obj.public_send(:require_auth)
  end
end
`)
	model := parseRubyForTest(t, "app/models/user.rb", `class User
  delegate :name, to: :profile
  attr_reader :profile
end
`)
	results := resolveRubyFiles(t, controller, model)
	ctrl := results["app/controllers/users_controller.rb"]

	want := map[string]string{
		"app/controllers::UsersController::require_auth": "",
		"app/controllers::UsersController::log_visit":    "",
	}
	for _, call := range ctrl.Resolved {
		if call.CallerQName == "app/controllers::UsersController" {
			if _, ok := want[call.TargetQName]; ok {
				want[call.TargetQName] = call.CallerQName
			}
		}
	}
	for target, caller := range want {
		if caller == "" {
			t.Errorf("filter callback %s not linked from the controller: resolved=%+v", target, ctrl.Resolved)
		}
	}
	for _, call := range ctrl.Resolved {
		if call.CallerQName == "app/controllers::UsersController::dyn" && call.TargetQName == "app/controllers::UsersController::require_auth" {
			t.Errorf("public_send must stay unresolved: %+v", call)
		}
	}

	mdl := results["app/models/user.rb"]
	linked := false
	for _, call := range mdl.Resolved {
		if call.CallerQName == "app/models::User::name" && call.TargetQName == "app/models::User::profile" {
			linked = true
		}
	}
	if !linked {
		t.Errorf("delegated User::name should link to User::profile: resolved=%+v unresolved=%+v", mdl.Resolved, mdl.Unresolved)
	}
	foundCaller := false
	for _, call := range ctrl.Resolved {
		if call.CallerQName == "app/controllers::UsersController::index" && call.TargetQName == "app/models::User::name" {
			foundCaller = true
		}
	}
	if !foundCaller {
		t.Errorf("u.name should resolve to the synthesized delegated method User::name: resolved=%+v unresolved=%+v", ctrl.Resolved, ctrl.Unresolved)
	}
}
