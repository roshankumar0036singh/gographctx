package lang

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
)

func TestRubyParserMetadataAndNilManager(t *testing.T) {
	if _, err := NewRubyParser(nil); !errors.Is(err, ErrNilTreeSitterManager) {
		t.Fatalf("NewRubyParser(nil) = %v, want ErrNilTreeSitterManager", err)
	}
	var nilParser *RubyParser
	if _, err := nilParser.Parse(context.Background(), "a.rb", nil); !errors.Is(err, ErrNilTreeSitterManager) {
		t.Fatalf("nil RubyParser.Parse = %v, want ErrNilTreeSitterManager", err)
	}

	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	defer mgr.Close()

	rp, err := NewRubyParser(mgr)
	if err != nil {
		t.Fatalf("NewRubyParser failed: %v", err)
	}
	if rp.Language() != "ruby" || !slices.Equal(rp.Extensions(), []string{".rb"}) {
		t.Fatalf("RubyParser metadata mismatch: lang=%q exts=%v", rp.Language(), rp.Extensions())
	}
}

func TestRubyParserExtractsNamesImportsMixinsAndCalls(t *testing.T) {
	rp := newTestRubyParser(t)
	src := []byte(`require "rails"
require_relative "../lib/concerns/auditable"

class Foo
  def Foo.bar
    new
  end
end

module Billing
  module Auditable
    def audit(entry)
      record(entry)
    end

    def collect(*args, **kwargs, &block, key:)
      process(args, kwargs, block, key)
    end
  end

  class Invoice < ApplicationRecord
    include Auditable
    extend ClassMethods
    prepend Timestamped

    class << self
      def load(id)
        find(id).decorate
      end
    end

    def save!
      self.class.transaction { persist! }
    end

    def self.build(attributes)
      new(attributes)
    end
  end
end

class Billing::SpecialInvoice
  def self.call
    Billing::Invoice.build({})
  end
end
`)

	pf, err := rp.Parse(context.Background(), "app/models/invoice.rb", src)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if pf.HasErrors() {
		t.Fatalf("expected error-free Ruby parse, got errors: %v", pf.ParseErrors)
	}
	if pf.Language != "ruby" || pf.Package != "app/models" {
		t.Fatalf("metadata mismatch: language=%q package=%q", pf.Language, pf.Package)
	}

	classByQName := make(map[string]parser.ParsedClass, len(pf.Classes))
	for _, cls := range pf.Classes {
		classByQName[cls.QName] = cls
	}
	if classByQName["app/models::Billing"].Kind != graph.KindModule ||
		classByQName["app/models::Billing::Auditable"].Kind != graph.KindModule {
		t.Fatalf("missing nested modules: %+v", pf.Classes)
	}
	invoice := classByQName["app/models::Billing::Invoice"]
	if invoice.Kind != graph.KindClass || !slices.Contains(invoice.Bases, "ApplicationRecord") ||
		!slices.Contains(invoice.Bases, "Auditable") || !slices.Contains(invoice.Bases, "Timestamped") ||
		!slices.Contains(invoice.Decorators, "ruby:extend:ClassMethods") {
		t.Fatalf("Invoice declaration or mixins mismatch: %+v", invoice)
	}
	if _, ok := classByQName["app/models::Billing::SpecialInvoice"]; !ok {
		t.Fatalf("missing namespaced class: %+v", pf.Classes)
	}

	functionByQName := make(map[string]parser.ParsedFunction, len(pf.Functions))
	for _, fn := range pf.Functions {
		functionByQName[fn.QName] = fn
	}
	for _, qname := range []string{
		"app/models::Billing::Auditable::audit",
		"app/models::Billing::Invoice::load",
		"app/models::Billing::Invoice::save!",
		"app/models::Billing::Invoice::build",
		"app/models::Foo::bar",
		"app/models::Billing::SpecialInvoice::call",
	} {
		if _, ok := functionByQName[qname]; !ok {
			t.Errorf("missing Ruby method %q in %+v", qname, functionByQName)
		}
	}
	if load := functionByQName["app/models::Billing::Invoice::load"]; !load.IsMethod || load.Receiver != "self" {
		t.Errorf("class << self method mismatch: %+v", load)
	}
	if build := functionByQName["app/models::Billing::Invoice::build"]; !build.IsMethod || build.Receiver != "self" {
		t.Errorf("singleton method mismatch: %+v", build)
	}
	if audit := functionByQName["app/models::Billing::Auditable::audit"]; len(audit.Params) != 1 || audit.Params[0].Name != "entry" {
		t.Errorf("instance method params mismatch: %+v", audit)
	}
	if collect := functionByQName["app/models::Billing::Auditable::collect"]; len(collect.Params) != 4 ||
		collect.Params[0].Name != "args" || collect.Params[1].Name != "kwargs" ||
		collect.Params[2].Name != "block" || collect.Params[3].Name != "key" {
		t.Errorf("splat, keyword, and block params should be normalized: %+v", collect.Params)
	}
	if functionByQName["app/models::Foo::bar"].QName != "app/models::Foo::bar" {
		t.Errorf("explicit class receiver duplicated in QName: %+v", functionByQName["app/models::Foo::bar"])
	}

	imports := make(map[string]parser.ParsedImport, len(pf.Imports))
	for _, imp := range pf.Imports {
		imports[imp.Path] = imp
	}
	if imports["rails"].Path == "" || imports["rails"].IsRelative ||
		imports["../lib/concerns/auditable"].Path == "" || !imports["../lib/concerns/auditable"].IsRelative {
		t.Fatalf("require imports mismatch: %+v", pf.Imports)
	}

	hasCall := func(caller, receiver, callee string) bool {
		for _, call := range pf.Calls {
			if call.CallerQName == caller && call.ReceiverName == receiver && call.CalleeName == callee {
				return true
			}
		}
		return false
	}
	if !hasCall("app/models::Billing::Invoice::load", "find(id)", "decorate") ||
		!hasCall("app/models::Billing::Invoice::save!", "self.class", "transaction") ||
		!hasCall("app/models::Billing::SpecialInvoice::call", "Billing::Invoice", "build") {
		t.Fatalf("missing receiver or chained calls: %+v", pf.Calls)
	}
}

func TestRubyParserDoesNotInferMetaprogrammedCallsOrDynamicRequires(t *testing.T) {
	rp := newTestRubyParser(t)
	src := []byte(`class Proxy
  def dispatch(method_name, path)
    public_send(method_name)
    send(:run_command)
    eval("fabricated_call()")
    require path
    require "lib/#{path}"
  end
end
`)
	pf, err := rp.Parse(context.Background(), "lib/proxy.rb", src)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if pf.HasErrors() {
		t.Fatalf("expected error-free Ruby parse, got errors: %v", pf.ParseErrors)
	}
	if len(pf.Imports) != 0 {
		t.Fatalf("dynamic require arguments must not become imports: %+v", pf.Imports)
	}
	seenDynamic := map[string]bool{}
	for _, call := range pf.Calls {
		switch call.CalleeName {
		case "public_send", "send", "eval":
			if !call.IsDynamic {
				t.Errorf("%s should be marked dynamic: %+v", call.CalleeName, call)
			}
			seenDynamic[call.CalleeName] = true
		case "fabricated_call", "run_command":
			t.Errorf("metaprogrammed target must not be fabricated as a call: %+v", call)
		}
	}
	if len(seenDynamic) != 3 {
		t.Fatalf("missing dynamic dispatch calls: seen=%v calls=%+v", seenDynamic, pf.Calls)
	}
}

func TestRubyParserExtractsLocalVarConstructors(t *testing.T) {
	rp := newTestRubyParser(t)
	src := `class Controller
  def initialize
    @repo = UserRepo.new
  end

  def call
    svc = OrderService.new
    svc.process
    @repo.find
  end
end
`
	pf, err := rp.Parse(context.Background(), "app/controller.rb", []byte(src))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	var gotRepo, gotSvc bool
	for _, lv := range pf.LocalVars {
		if lv.Name == "@repo" && lv.InitReceiver == "UserRepo" && lv.InitCallee == "new" && lv.IsConstructor {
			gotRepo = true
		}
		if lv.Name == "svc" && lv.InitReceiver == "OrderService" && lv.InitCallee == "new" && lv.IsConstructor {
			gotSvc = true
		}
	}
	if !gotRepo || !gotSvc {
		t.Fatalf("expected @repo and svc constructor LocalVars, got %+v", pf.LocalVars)
	}
}

func newTestRubyParser(t *testing.T) *RubyParser {
	t.Helper()
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	if _, err := mgr.Language(rubyLanguage); errors.Is(err, treesitter.ErrUnsupportedLanguage) {
		t.Skip("Ruby Tree-sitter grammar registration is provided by Track A")
	} else if err != nil {
		t.Fatalf("Ruby grammar lookup failed: %v", err)
	}

	rp, err := NewRubyParser(mgr)
	if err != nil {
		t.Fatalf("NewRubyParser failed: %v", err)
	}
	return rp
}

func TestRubyParserExtractsAttrsSettersSuperSubscriptsAndAnnotations(t *testing.T) {
	rp := newTestRubyParser(t)
	src := []byte(`module Faraday
  class Env
    attr_reader :url
    attr_accessor :body
    attr_writer :headers
    alias size_alias body

    #: (Env other) -> Env
    def merge(other)
      self.body = +''
      v = self[:body]
      self[:body] = v
      super
      url
      items.each do |item|
        item
        helper
      end
      other_local = 1
      other_local
    end

    def initialize(x)
      super(x)
    end
  end
end
`)
	pf, err := rp.Parse(context.Background(), "lib/faraday/env.rb", src)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	fnByName := make(map[string]parser.ParsedFunction, len(pf.Functions))
	for _, fn := range pf.Functions {
		fnByName[fn.Name] = fn
	}
	for _, name := range []string{"url", "body", "body=", "headers=", "size_alias"} {
		if _, ok := fnByName[name]; !ok {
			t.Errorf("missing synthetic Ruby method %q in %+v", name, pf.Functions)
		}
	}
	mergeFn := fnByName["merge"]
	if mergeFn.ReturnType != "Env" || len(mergeFn.Params) != 1 || mergeFn.Params[0].Type != "Env" {
		t.Errorf("RBS inline comment types mismatch: %+v", mergeFn)
	}

	hasCall := func(caller, receiver, callee string) bool {
		for _, c := range pf.Calls {
			if c.CallerQName == caller && c.ReceiverName == receiver && c.CalleeName == callee {
				return true
			}
		}
		return false
	}
	mergeQ := "lib/faraday::Faraday::Env::merge"
	initQ := "lib/faraday::Faraday::Env::initialize"
	if !hasCall(mergeQ, "self", "body=") {
		t.Errorf("expected setter call body= in %+v", pf.Calls)
	}
	if hasCall(mergeQ, "self", "body") {
		t.Errorf("unexpected getter call body on assignment LHS in %+v", pf.Calls)
	}
	if !hasCall(mergeQ, "self", "[]") || !hasCall(mergeQ, "self", "[]=") {
		t.Errorf("expected [] and []= element calls in %+v", pf.Calls)
	}
	if !hasCall(mergeQ, "super", "merge") || !hasCall(initQ, "super", "initialize") {
		t.Errorf("expected super calls in %+v", pf.Calls)
	}
	if !hasCall(mergeQ, "", "url") || !hasCall(mergeQ, "", "helper") {
		t.Errorf("expected bare identifier candidate calls url and helper in %+v", pf.Calls)
	}
	if hasCall(mergeQ, "", "item") || hasCall(mergeQ, "", "other_local") {
		t.Errorf("shadowed block param or local var emitted as bare call in %+v", pf.Calls)
	}
}

func FuzzParseRuby(f *testing.F) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		f.Fatalf("NewManager failed: %v", err)
	}
	f.Cleanup(func() { _ = mgr.Close() })

	rp, err := NewRubyParser(mgr)
	if err != nil {
		f.Fatalf("NewRubyParser failed: %v", err)
	}

	f.Add([]byte{})
	f.Add([]byte(`module Billing
  class Invoice
    class << self
      #: (String id) -> Invoice
      def load(id)
        find(id)
      end
    end

    #: (Symbol k, untyped v) -> void
    def assign(k, v)
      self[k] = v
      self[k]
    end

    def template
      <<~HEREDOC
        hello #{self[:name]}
      HEREDOC
    end
  end
end
`))
	f.Add([]byte("class << self\n  def f(x)\n    <<-SQL\n      SELECT * FROM #{x}\n    SQL\n  end\nend\n"))
	f.Add([]byte("#: (Integer) -> String\nself[k] = v\n<<~EOF\nunterminated"))

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64*1024 {
			return
		}
		_, _ = rp.Parse(context.Background(), "fuzz.rb", data)
	})
}
