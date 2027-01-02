package lang

import (
	"context"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/parser"
)

func rubyHasFunction(pf *parser.ParsedFile, qname string) bool {
	for _, fn := range pf.Functions {
		if fn.QName == qname {
			return true
		}
	}
	return false
}

func rubyHasCall(pf *parser.ParsedFile, caller, receiver, callee string) bool {
	for _, c := range pf.Calls {
		if c.CallerQName == caller && c.ReceiverName == receiver && c.CalleeName == callee {
			return true
		}
	}
	return false
}

func TestRubyParserSynthesizesDelegatedMethods(t *testing.T) {
	rp := newTestRubyParser(t)
	src := []byte(`class User
  delegate :name, :email, to: :profile
  delegate :id, to: :account, prefix: true
  delegate :city, to: :account, prefix: :acct
  delegate :token, to: :@svc
  delegate :orphan, prefix: true

  def profile
  end
end

def delegate_outside
  delegate :nope, to: :profile
end
`)
	pf, err := rp.Parse(context.Background(), "app/models/user.rb", src)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	for _, name := range []string{"name", "email", "account_id", "acct_city", "token"} {
		if !rubyHasFunction(pf, "app/models::User::"+name) {
			t.Errorf("missing synthesized delegated method %q: %+v", name, pf.Functions)
		}
	}
	for _, name := range []string{"id", "city", "profile_orphan", "orphan", "nope"} {
		if rubyHasFunction(pf, "app/models::User::"+name) {
			t.Errorf("unexpected synthesized method %q", name)
		}
	}
	if !rubyHasCall(pf, "app/models::User::name", "profile", "name") {
		t.Errorf("delegated User::name should forward to profile.name: %+v", pf.Calls)
	}
	if !rubyHasCall(pf, "app/models::User::name", "", "profile") {
		t.Errorf("delegated User::name should read its target profile: %+v", pf.Calls)
	}
	if !rubyHasCall(pf, "app/models::User::account_id", "account", "id") {
		t.Errorf("prefixed delegated method should forward to account.id: %+v", pf.Calls)
	}
	if !rubyHasCall(pf, "app/models::User::token", "@svc", "token") {
		t.Errorf("delegate to @svc should forward to @svc.token: %+v", pf.Calls)
	}
}

func TestRubyParserLinksControllerFilterCallbacks(t *testing.T) {
	rp := newTestRubyParser(t)
	src := []byte(`class UsersController < ApplicationController
  before_action :require_auth, :load_account, only: [:index, :show], if: :enabled?
  after_action 'log_visit'
  around_action :wrap_request
  prepend_before_action :set_locale
  skip_before_action :require_auth, only: [:new]
  before_action do
    inline_only
  end

  def index
  end
end
`)
	pf, err := rp.Parse(context.Background(), "app/controllers/users_controller.rb", src)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	ctrl := "app/controllers::UsersController"
	for _, name := range []string{"require_auth", "load_account", "log_visit", "wrap_request", "set_locale"} {
		if !rubyHasCall(pf, ctrl, "", name) {
			t.Errorf("missing filter link %s -> %s: %+v", ctrl, name, pf.Calls)
		}
	}
	for _, name := range []string{"index", "show", "enabled?", "new"} {
		if rubyHasCall(pf, ctrl, "", name) {
			t.Errorf("filter option %q must not be linked as a callback", name)
		}
	}
	count := 0
	for _, c := range pf.Calls {
		if c.CallerQName == ctrl && c.CalleeName == "require_auth" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("skip_before_action must not add a callback link; got %d links to require_auth", count)
	}
}
