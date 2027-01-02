"""Compare pinned open-source repositories from a clean working directory. Run in a disposable environment."""
import json
import os
from pathlib import Path
import re
import statistics
import shutil
import subprocess
import tempfile
import time

import psutil


def run(cmd, cwd, sample=False):
    """Include process startup. Sample the largest individual process in the CLI tree."""
    peak = 0
    with tempfile.TemporaryFile() as output:
        start = time.perf_counter()
        with subprocess.Popen(cmd, cwd=cwd, stdout=output, stderr=subprocess.STDOUT) as proc:
            if sample:
                try:
                    parent = psutil.Process(proc.pid)
                    while proc.poll() is None:
                        for child in [parent, *parent.children(recursive=True)]:
                            try:
                                peak = max(peak, child.memory_info().rss)
                            except psutil.NoSuchProcess:
                                pass
                        time.sleep(0.01)
                except psutil.NoSuchProcess:
                    pass
            status = proc.wait()
        elapsed = round((time.perf_counter() - start) * 1000, 2)
        output.seek(0)
        text = output.read().decode("utf-8", errors="replace")
    if status:
        raise RuntimeError(f"{cmd} failed: {text}")
    return text, elapsed, round(peak / 2**20, 2)



REPOS = {
    "flask": ("pallets/flask", "2c1b30d0503cfb064f1cb252e6614a06915a362a"),
    "gin": ("gin-gonic/gin", "75ccf94d605a05fe24817fc2f166f6f2959d5cea"),
    "axios": ("axios/axios", "b2cb45d5a533a5465c99559b16987e4d5fc08cbc"),
}


def index(tool, name):
    source = Path(name)
    sha = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=source, text=True).strip()
    if sha != REPOS[name][1] or subprocess.check_output(["git", "status", "--porcelain"], cwd=source):
        raise ValueError(f"Unexpected checkout: {name}")
    repo = Path(f"{tool}-{name}").resolve()
    shutil.copytree(source, repo, ignore=shutil.ignore_patterns(".git"))
    cmd = [shutil.which(tool)]
    if tool == "cgc":
        cmd += ["--database", "kuzudb", "--db-path", str(Path(name+".db").resolve())]
    log, ms, rss = run(cmd + ["index", "."], repo, True)
    Path(f"{tool}-{name}.log").write_text(log, encoding="utf-8")
    if tool == "cgc" and "Successfully finished indexing" not in log:
        raise ValueError(log)
    result = dict(repo=name, commit=sha, tool=tool, index_ms=ms, peak_mib=rss)
    Path(f"{tool}-{name}.json").write_text(json.dumps(result))
    print(result, flush=True)



# Direct internal callees, keyed by source file and caller. Repeated calls count once.
ORACLE = {
    "flask": [
        ("src/flask/templating.py", name, [f"src/flask/templating.py:{helper}"])
        for name, helper in [
            ("render_template", "_render"), ("render_template_string", "_render"),
            ("stream_template", "_stream"), ("stream_template_string", "_stream"),
        ]
    ],
    "gin": [
        ("routergroup.go", "gin::RouterGroup::Group",
         ["routergroup.go:combineHandlers", "routergroup.go:calculateAbsolutePath"]),
        ("routergroup.go", "handle", ["routergroup.go:calculateAbsolutePath",
         "routergroup.go:combineHandlers", "gin.go:addRoute", "routergroup.go:returnObj"]),
        ("context.go", "AbortWithStatusJSON", ["context.go:Abort", "context.go:JSON"]),
        ("context.go", "BindJSON", ["context.go:MustBindWith"]),
    ],
    "axios": [
        ("lib/core/buildFullPath.js", "buildFullPath",
         ["lib/helpers/isAbsoluteURL.js:isAbsoluteURL", "lib/helpers/combineURLs.js:combineURLs"]),
        ("lib/helpers/isAxiosError.js", "isAxiosError", ["lib/utils.js:isObject"]),
        ("lib/utils.js", "isStream", ["lib/utils.js:isObject", "lib/utils.js:isFunction"]),
        ("lib/utils.js", "isFormData", ["lib/utils.js:isFunction", "lib/utils.js:kindOf"]),
    ],
}


def score(tool, name):
    repo = Path(f"{tool}-{name}").resolve()
    result = json.loads(Path(f"{tool}-{name}.json").read_text())
    cmd = [shutil.which(tool)]
    if tool == "cgc":
        cmd += ["--database", "kuzudb", "--db-path", str(Path(name+".db").resolve()), "query"]
        def query(statement):
            raw, ms, _ = run(cmd + [statement], repo)
            return json.loads(re.search(r"(?ms)^\[.*\]\s*$", raw).group()), ms
        counts, _ = query("MATCH (a:Function)-[:CALLS]->(b:Function) RETURN count(*) AS total")
        result["calls"] = counts[0]["total"]
    else:
        raw, _, _ = run(cmd + ["stats", "--format", "json"], repo)
        stats = json.loads(raw)["graph_stats"]
        result["calls"] = stats["edges_by_kind"]["CALLS"]
        result["likely"] = stats["edges_by_kind"].get("LIKELY_CALLS", 0)
        result["coverage"] = stats["resolution_coverage"]
    cases = []
    tp = fp = fn = 0
    for file, symbol, expected in ORACLE[name]:
        if tool == "cgc":
            rows, ms = query("MATCH (a:Function)-[:CALLS]->(b:Function) "
                             f"WHERE a.name = '{symbol.split('::')[-1]}' AND a.path = '{repo.as_posix()}/{file}' "
                             "RETURN b.name AS target, b.path AS file")
            actual = {Path(r["file"]).relative_to(repo).as_posix()+":"+r["target"] for r in rows}
        else:
            raw, ms, _ = run(cmd + ["query", "--format", "json", "get_callees", symbol], repo)
            response = json.loads(raw)
            data = response["data"]
            if response.get("truncated") or data["target"]["file"] != file:
                raise ValueError(symbol)
            actual = {r["symbol"]["file"]+":"+r["symbol"]["name"] for r in data.get("callees") or []
                      if r["edge_kind"] == "CALLS"}
        cases.append(dict(file=file, caller=symbol, expected=expected, actual=sorted(actual), ms=ms))
        tp += len(actual.intersection(expected))
        fp += len(actual.difference(expected))
        fn += len(set(expected)-actual)
    result.update(cases=cases, tp=tp, fp=fp, fn=fn, median_ms=statistics.median(c["ms"] for c in cases))
    Path(f"{tool}-{name}-score.json").write_text(json.dumps(result, indent=2))
    print(name, tool, tp, fp, fn, flush=True)


if __name__ == "__main__":
    os.environ.update(PYTHONUTF8="1", COLUMNS="1000")
    for tool in ("gographctx", "cgc"):
        if not shutil.which(tool):
            raise SystemExit(f"Missing {tool} on PATH")
        for name in REPOS:
            index(tool, name)
            score(tool, name)
