<div align="center">

<p>
  <a href="README.md">English</a> ·
  <a href="README.zh-CN.md">简体中文</a> ·
  <a href="README.ja.md">日本語</a> ·
  <a href="README.ko.md">한국어</a> ·
  <a href="README.es.md">Español</a> ·
  <strong>Português (BR)</strong> ·
  <a href="README.de.md">Deutsch</a> ·
  <a href="README.fr.md">Français</a>
</p>

<img src="docs/assets/banner-light-animated.gif" alt="GoGraphCtx — Indexador de grafo de código em binário único e servidor MCP" width="100%"/>

<h1>GoGraphCtx</h1>

<p>
  <strong>Indexador de Grafo de Código em Binário Único, Zero Dependências e Servidor MCP com Níveis de Confiança</strong>
</p>

<p>
  <a href="https://github.com/roshankumar0036singh/gographctx/actions/workflows/unit-tests.yml"><img src="https://github.com/roshankumar0036singh/gographctx/actions/workflows/unit-tests.yml/badge.svg" alt="Unit Tests"></a>
  <a href="https://github.com/roshankumar0036singh/gographctx/actions/workflows/lint-security.yml"><img src="https://github.com/roshankumar0036singh/gographctx/actions/workflows/lint-security.yml/badge.svg" alt="Lint & Security"></a>
  <img src="https://img.shields.io/badge/Go-1.25+-00ADD8?logo=go&logoColor=white" alt="Go 1.25+">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-green.svg" alt="MIT License"></a>
  <img src="https://img.shields.io/badge/Binary-15.8%20MB%20Static-22c55e" alt="15.8 MB Static Binary">
  <img src="https://img.shields.io/badge/Database-Zero%20External%20DB-0ea5e9" alt="Zero External DB">
  <img src="https://img.shields.io/badge/MCP-14%20Focused%20Tools-8b5cf6" alt="14 ferramentas MCP">
  <a href="CONTRIBUTING.md"><img src="https://img.shields.io/badge/PRs-Welcome-brightgreen.svg" alt="PRs Welcome"></a>
</p>

<p>
  <em>Entregue ao Claude Code, Cursor, Windsurf, VS Code Copilot e Cline um grafo de chamadas preciso, análise de impacto e estrutura do repositório em <strong>533ms</strong>—sem Neo4j, Docker ou Python.</em>
</p>

</div>

---

## Demonstração Rápida

<p align="center">
  <img src="docs/assets/gographctx-demo.gif" alt="Demonstração de terminal do GoGraphCtx" width="100%"/>
</p>

<details>
<summary><strong>Ver Infográfico Comparativo e Arquitetura</strong></summary>
<p align="center">
  <img src="docs/assets/comparison-light.png" alt="Comparativo GoGraphCtx vs Grep e bancos de grafo" width="100%"/>
</p>
</details>

---

## Por Que Usar o GoGraphCtx?

1. **Fim do desperdício de tokens com `grep`:** Responde consultas estruturais dentro de um orçamento configurável (`4000` tokens padrão), sem poluir o contexto com comentários ou homônimos.
2. **8 Níveis de Confiança Transparentes:** Separa arestas confirmadas (`CALLS`) de hipóteses (`LIKELY_CALLS` / `CallSite`), garantindo segurança em refatorações automatizadas.
3. **Binário Estático de 15.8 MB sem Banco Externo:** Parsers `gotreesitter` em Go puro (`CGO_ENABLED=0`) para **Go, Python, TypeScript/TSX, JavaScript/JSX, Rust e Java**.
4. **14 ferramentas MCP com orçamento de tokens:** Consultas estruturais com limite de tokens (padrão: 4000), indicação de truncamento, caminhos relativos ao repositório e resumo de confiança.
5. **Watcher Incremental em Tempo Real (`~22.8ms`):** `fsnotify` atualiza somente arquivos modificados e dependentes afetados durante sessões MCP ativas.

---

## Início Rápido

```bash
curl -fsSL https://raw.githubusercontent.com/roshankumar0036singh/gographctx/main/scripts/install.sh | sh
# ou com Go 1.25+: go install github.com/roshankumar0036singh/gographctx/cmd/gographctx@latest

gographctx index ./your-repo
gographctx stats ./your-repo
gographctx query get_impact pkg::Service::Handle --path ./your-repo
```

```bash
# Claude Code MCP
claude mcp add gographctx -- gographctx watch /absolute/path/to/your/repo
```

---

## Benchmarks Medidos

Executado com [`cmd/ggctx-bench`](cmd/ggctx-bench/main.go) (`go1.25.1`, `windows/amd64`, 16 vCPUs):

| Métrica | Medido | Meta SLA |
|---|---|---|
| **Repositório Python estilo Flask** (83 `.py`) | **533.39 ms** / **51.02 MB RSS** | `< 1s` / `< 80 MB` |
| **Monorepo Go** (1.000 `.go`) | **1,401.70 ms** / **116.92 MB RSS** | `< 3s` / `< 150 MB` |
| **Arestas de alta confiança (Flask)** | **100.0%** | `>= 85%` |
| **Atualização incremental (p50)** | **22.78 ms** (corpo) / **22.77 ms** (export) | `< 50ms` / `< 100ms` |
| **Latência MCP (p95, em processo)** | **3,80 ms** | `< 10 ms` |
| **Inicialização a frio da CLI (p50)** | **22,80 ms** | `< 50 ms` |
| **Binário estático sem símbolos de depuração** | **15,79 MB** | `< 30 MB` |

Veja [docs/benchmarks.md](docs/benchmarks.md) para a comparação detalhada contra **CGC**, **SCIP**, **Universal Ctags**, **ast-grep**, **Serena** e **ripgrep** (incluindo **98,4% de precisão no Flask** vs. **69,2% no CGC**, transparência `unresolved_hints` e `~492 ms` vs. `92,7 s` de indexação).

## 14 ferramentas MCP

| Ferramenta | Finalidade | Parâmetros principais |
|---|---|---|
| `find_symbol` | Busca de símbolos por nome, tipo, arquivo e linguagem | `name`, `kind`, `file`, `language`, `exported_only`, `limit` |
| `get_callers` | Chamadores diretos, com confiança e locais de chamada | `symbol`, `file`, `include_likely`, `limit` |
| `get_callees` | Chamadas diretas realizadas pelo símbolo | `symbol`, `file`, `include_likely`, `limit` |
| `get_impact` | Impacto transitivo sobre dependentes | `symbol`, `file`, `max_depth`, `limit` |
| `file_outline` | Estrutura de símbolos e importações de um arquivo | `file`, `include_private` |
| `search_code` | Busca com múltiplos filtros e complexidade ciclomática | `name_pattern`, `qname_pattern`, `kinds`, `min_complexity`, `max_complexity` |
| `repo_overview` | Métricas, linguagens e cobertura de resolução | `include_top_complex`, `limit` |
| `get_hierarchy` | Hierarquia de tipos, interfaces e métodos | `symbol`, `file`, `direction`, `max_depth`, `limit` |
| `trace_path` | Caminhos direcionados mais curtos entre símbolos | `from_symbol`, `to_symbol`, `max_depth`, `max_paths`, `edge_scope` |
| `find_references` | Referências de chamadas, tipos, campos e hierarquia | `symbol`, `file`, `kind_filter`, `include_likely`, `limit` |
| `find_dead_code` | Símbolos potencialmente não utilizados | `file_pattern`, `kinds`, `exclude_exported`, `include_entrypoints`, `limit` |
| `get_dependencies` | Dependências de arquivos/pacotes e ciclos de importação | `target`, `direction`, `include_external`, `detect_cycles`, `limit` |
| `get_symbol_source` | Leitura das linhas de código-fonte de um símbolo | `symbol`, `file`, `context_lines`, `max_lines` |
| `get_unresolved_sites` | Chamadas sem aresta resolvida, agrupadas por motivo | `file`, `status`, `limit` |

Consulte a [referência de ferramentas MCP](docs/mcp-tools.md) para os esquemas e detalhes das consultas.

## Documentação

- [Referência de Ferramentas MCP](docs/mcp-tools.md) · [CLI e Configuração](docs/cli-and-config.md) · [Arquitetura](docs/architecture.md) · [Linguagens Suportadas](docs/languages.md) · [Benchmarks](docs/benchmarks.md) · [Guia de Contribuição](CONTRIBUTING.md)

Se o GoGraphCtx ajudar seu fluxo de trabalho com IA, considere deixar uma **Star**!
