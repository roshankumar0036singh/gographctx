package pipeline_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/config"
	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/pipeline"
)

var scalaFixtures = map[string]string{
	"src/main/scala/com/acme/model/Event.scala": `package com.acme.model

case class Event(id: String, kind: String, payload: String) {
  def isValid: Boolean = id.nonEmpty && kind.nonEmpty
}

object Event {
  def fromLine(line: String): Event = {
    val parts = line.split(",")
    Event(parts(0), parts(1), parts(2))
  }
}
`,
	"src/main/scala/com/acme/spark/EventJob.scala": `package com.acme.spark

import org.apache.spark.sql.SparkSession
import com.acme.model.{Event => Ev}
import com.acme.service.EventService

object EventJob {
  def main(args: Array[String]): Unit = {
    val spark = SparkSession.builder()
    val service = EventService()
    val event = Ev.fromLine(args(0))
    service.process(event)
  }
}
`,
	"src/main/scala/com/acme/service/EventService.scala": `package com.acme.service

import com.acme.model.Event
import com.acme.store.EventStore

trait Logging {
  def log(msg: String): Unit = println(msg)
}

trait Metrics {
  def log(msg: String): Unit = println(msg)
  def count(name: String): Unit = ()
}

class EventService(val store: EventStore) extends Logging with Metrics {
  def process(event: Event): Boolean = {
    log("processing")
    if (event.isValid) {
      store.save(event)
    } else {
      false
    }
  }
}

object EventService {
  def apply(): EventService = new EventService(new EventStore())
}
`,
	"src/main/scala/com/acme/store/EventStore.scala": `package com.acme.store

import com.acme.model.Event

class EventStore {
  def save(event: Event): Boolean = true
  def find(id: String): Event = Event(id, "unknown", "")
}
`,
	"src/main/scala/com/acme/http/EventRoutes.scala": `package com.acme.http

import akka.http.scaladsl.server.Directives
import com.acme.model.Event
import com.acme.service.EventService
import com.acme.store.EventStore

class EventRoutes(val service: EventService, val store: EventStore) {
  def getEvent(id: String): Event = {
    val found = store.find(id)
    respond(found)
  }

  def postEvent(body: String): Boolean = {
    val event = Event.fromLine(body)
    service.process(event)
  }

  def respond(event: Event): Event = event
}
`,
	"scripts/summary.sc": `import com.acme.store.EventStore

val store = new EventStore()
val e = store.find("1")
println(e)
`,
	"target/scala-2.13/generated/Generated.scala": "package generated\nobject Generated {\n  def gen(): Unit = ()\n}\n",
	"project/target/Build.scala":                  "object Build\n",
}

func writeScalaFixtures(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, src := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func indexScala(t *testing.T, root string, cfg config.Config, opts pipeline.IndexOptions) *pipeline.IndexResult {
	t.Helper()
	res, err := pipeline.IndexRepository(context.Background(), root, cfg, opts)
	if err != nil {
		t.Fatalf("IndexRepository: %v", err)
	}
	if len(res.Errors) != 0 {
		t.Fatalf("unexpected index errors: %v", res.Errors)
	}
	return res
}

func TestScalaLanguageDetectionAndRegistration(t *testing.T) {
	for _, path := range []string{"src/main/scala/App.scala", "scripts/build.sc", "UPPER.SCALA"} {
		if got, ok := pipeline.DetectLanguage(path, nil); !ok || got != "scala" {
			t.Errorf("DetectLanguage(%q, nil) = (%q, %v), want (scala, true)", path, got, ok)
		}
	}
	preg, err := pipeline.DefaultParserRegistry(nil)
	if err == nil || preg != nil {
		t.Fatalf("DefaultParserRegistry(nil) = (%v, %v), want nil manager error", preg, err)
	}
	if !slices.Contains(config.DefaultLanguages, "scala") {
		t.Errorf("DefaultLanguages = %v, want scala enabled", config.DefaultLanguages)
	}
	rreg, err := pipeline.DefaultResolverRegistry()
	if err != nil {
		t.Fatalf("DefaultResolverRegistry: %v", err)
	}
	if _, ok := rreg.Get("scala"); !ok {
		t.Errorf("DefaultResolverRegistry has no scala resolver")
	}
}

// TestScalaSparkHTTPServicePipeline indexes a multi-file Scala service made of a
// Spark batch job, an Akka HTTP route layer, a service with mixed-in traits, a
// store, and a .sc script, and checks the cross-file call edges end to end.
func TestScalaSparkHTTPServicePipeline(t *testing.T) {
	root := t.TempDir()
	writeScalaFixtures(t, root, scalaFixtures)

	check := func(opts pipeline.IndexOptions) {
		t.Helper()
		res := indexScala(t, root, config.DefaultConfig(), opts)
		if got := res.Discovery.Stats.CountByLang["scala"]; got != 6 {
			t.Fatalf("CountByLang[scala] = %d, want 6 (.scala sources + .sc script, target/ ignored); files=%+v", got, res.Discovery.Files)
		}
		for _, f := range res.Discovery.Files {
			if strings.Contains(f.RelPath, "target/") {
				t.Errorf("generated file under target/ was indexed: %s", f.RelPath)
			}
		}
		res.Graph.View(func(v *graph.ReadView) {
			node := func(q string) graph.Node {
				n, err := v.GetUniqueByQName(q)
				if err != nil {
					t.Fatalf("%s: %v", q, err)
				}
				return n
			}
			wantCalls := []struct {
				caller, target string
				tier           graph.ResolutionTier
			}{
				// Spark job: companion apply() desugaring and renamed grouped import.
				{"com.acme.spark::EventJob::main", "com.acme.service::EventService$::apply", graph.TierQualifiedImport},
				{"com.acme.spark::EventJob::main", "com.acme.model::Event$::fromLine", graph.TierQualifiedImport},
				{"com.acme.spark::EventJob::main", "com.acme.service::EventService::process", graph.TierReceiverType},
				// Service: constructor field receiver and rightmost-mixin trait dispatch.
				{"com.acme.service::EventService::process", "com.acme.store::EventStore::save", graph.TierReceiverType},
				{"com.acme.service::EventService::process", "com.acme.service::Metrics::log", graph.TierSelf},
				// HTTP routes.
				{"com.acme.http::EventRoutes::getEvent", "com.acme.store::EventStore::find", graph.TierReceiverType},
				{"com.acme.http::EventRoutes::getEvent", "com.acme.http::EventRoutes::respond", graph.TierSelf},
				{"com.acme.http::EventRoutes::postEvent", "com.acme.model::Event$::fromLine", graph.TierQualifiedImport},
				{"com.acme.http::EventRoutes::postEvent", "com.acme.service::EventService::process", graph.TierReceiverType},
			}
			for _, wc := range wantCalls {
				edge, ok := v.GetEdge(node(wc.caller).UID, node(wc.target).UID, graph.EdgeCalls)
				if !ok {
					t.Errorf("missing CALLS edge %s -> %s (force=%v)", wc.caller, wc.target, opts.Force)
				} else if edge.Tier != wc.tier {
					t.Errorf("%s -> %s tier = %v, want %v", wc.caller, wc.target, edge.Tier, wc.tier)
				}
			}
			if v.HasEdge(node("com.acme.service::EventService::process").UID, node("com.acme.service::Logging::log").UID, graph.EdgeCalls) {
				t.Errorf("process -> Logging::log: left mixin should lose to rightmost Metrics::log")
			}
			svc := node("com.acme.service::EventService").UID
			for _, trait := range []string{"com.acme.service::Logging", "com.acme.service::Metrics"} {
				if !v.HasEdge(svc, node(trait).UID, graph.EdgeImplements) {
					t.Errorf("missing IMPLEMENTS edge EventService -> %s", trait)
				}
			}
		})

		var sparkExternal bool
		for _, cs := range res.Graph.GetCallSites() {
			if cs.File == "src/main/scala/com/acme/spark/EventJob.scala" && cs.CalleeExpr == "SparkSession.builder" {
				sparkExternal = cs.Status == graph.CallStatusExternal
			}
		}
		if !sparkExternal {
			t.Errorf("SparkSession.builder should be classified as an external call")
		}
	}

	check(pipeline.IndexOptions{Force: true})
	// Incremental re-index after editing the HTTP routes resolves against the stored graph.
	writeScalaFixtures(t, root, map[string]string{
		"src/main/scala/com/acme/http/EventRoutes.scala": scalaFixtures["src/main/scala/com/acme/http/EventRoutes.scala"] + "// edited\n",
	})
	check(pipeline.IndexOptions{})
}

func TestScalaLanguageFilter(t *testing.T) {
	root := t.TempDir()
	writeScalaFixtures(t, root, scalaFixtures)
	writeScalaFixtures(t, root, map[string]string{"Main.java": "class Main {}\n"})

	cfg := config.DefaultConfig()
	cfg.Languages = []string{"java"}
	res := indexScala(t, root, cfg, pipeline.IndexOptions{Force: true})
	if got := res.Discovery.Stats.CountByLang["scala"]; got != 0 {
		t.Errorf("CountByLang[scala] = %d with languages=[java], want 0", got)
	}

	cfg.Languages = []string{"scala"}
	res = indexScala(t, root, cfg, pipeline.IndexOptions{Force: true})
	if got := res.Discovery.Stats.CountByLang["scala"]; got != 6 {
		t.Errorf("CountByLang[scala] = %d with languages=[scala], want 6", got)
	}
	if got := res.Discovery.Stats.CountByLang["java"]; got != 0 {
		t.Errorf("CountByLang[java] = %d with languages=[scala], want 0", got)
	}
}
