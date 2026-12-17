<img src="docs/logo.svg" alt="gorus logo" width="88" align="right">

# gorus: fast local memory for AI agents

[![CI](https://github.com/chadixearth/gorus/actions/workflows/ci.yml/badge.svg)](https://github.com/chadixearth/gorus/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/chadixearth/gorus)](https://github.com/chadixearth/gorus/releases)
[![Zero Dependencies](https://img.shields.io/badge/dependencies-0%20(Go%20stdlib)-0a6a7e)](go.mod)
[![Go Reference](https://pkg.go.dev/badge/github.com/chadixearth/gorus.svg)](https://pkg.go.dev/github.com/chadixearth/gorus)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![gorus MCP server on Glama](https://glama.ai/mcp/servers/chadixearth/gorus/badges/score.svg)](https://glama.ai/mcp/servers/chadixearth/gorus)
[![Indexed on TensorBlock MCP Index](https://mcp-index.tensorblock.co/v1/servers/github-chadixearth-gorus-3e0d04bd/badge.svg)](https://www.tensorblock.co/mcp/servers/github-chadixearth-gorus-3e0d04bd)


**Long-term memory store and MCP server for AI coding agents (Claude Code, Cursor, Codex, Gemini CLI) in one zero-dependency static Go binary.** Agents store decisions, lessons and facts, and retrieve them with hybrid BM25 + quantized vector + rule-based entity-graph search in about a millisecond. In Claude Code, a hook adds the memories that match each prompt on its own, and nothing when none does. No Python, GPU, API key or database server is needed.

[Website](https://chadixearth.github.io/gorus/) · [Complete guide](GUIDE.md) · [Automatic recall hooks](https://chadixearth.github.io/gorus/claude-code-memory-hooks/) · [Setup for every MCP client](https://chadixearth.github.io/gorus/mcp-memory-server/) · [Claude Code vs MEMORY.md](https://chadixearth.github.io/gorus/claude-code-memory/) · [vs Mem0 & others](https://chadixearth.github.io/gorus/vs-mem0/) · [Architecture](https://chadixearth.github.io/gorus/architecture/) · [Changelog](CHANGELOG.md) · [Glama](https://glama.ai/mcp/servers/chadixearth/gorus)

| Zero deps | ~1 ms writes | 9.4 ms p95 @ 100k | ~285 tokens / recall |
|---|---|---|---|
| Pure Go stdlib (`go.mod` has 0 `require` lines) | 1.2 ms @ 10k, 3.5 ms @ 100k with dedup | Full hybrid search + entity graph on laptop CPU | Token-budgeted output, never a file dump |

![gorus storing three memories and finding them again with a hybrid search, plus a linked memory from the entity graph](docs/demo.gif)

> **Why not just use Claude Code's built-in `MEMORY.md` files?**
> Markdown memory files work when you have 10 notes. Once you have hundreds across repos, dumping files into context wastes thousands of tokens and misses cross-project lessons. **gorus** keeps everything in one greppable `memories.jsonl`, recalls only the relevant ~285 tokens via hybrid BM25 + semantic vectors + entity links, deduplicates automatically, and shares memory across Claude Code, Cursor, Codex and CLI scripts simultaneously. You can import your existing Claude memories in one line: `gorus import ~/.claude/projects/<project>/memory -ns myproject`.

## Quick start

**1. Install** (no Go required — Homebrew, SHA-256 verified installers, or [Releases](https://github.com/chadixearth/gorus/releases)):

```bash
# macOS / Linux (Homebrew)
brew install chadixearth/tap/gorus

# macOS / Linux (curl)
curl -fsSL https://raw.githubusercontent.com/chadixearth/gorus/main/install.sh | sh
```

```powershell
# Windows (PowerShell)
irm https://raw.githubusercontent.com/chadixearth/gorus/main/install.ps1 | iex
```

Or with **Go 1.22+**: `go install github.com/chadixearth/gorus/cmd/gorus@latest` · **Docker**: `docker run -i --rm -v ~/.gorus:/data ghcr.io/chadixearth/gorus`

**2. Connect Claude Code.** The plugin registers the MCP server and the [automatic recall hooks](#automatic-recall-claude-code-hooks) in one step (it needs gorus 0.2.0 or later). Type this in Claude Code:

```text
/plugin marketplace add chadixearth/gorus
/plugin install gorus@gorus
```

To register the MCP server only, from a terminal: `claude mcp add gorus --scope user -- gorus mcp`.

**3. Try it:**

```bash
gorus model pull minishlab/potion-base-8M             # optional 7.6 MiB pure-Go semantic model (recommended)
gorus add "Use RS256 JWTs in AuthService; HS256 leaked via a shared CI secret" -kind decision -tags auth
gorus search "jwt signing"
```

**Other agents:** **Gemini CLI**: `gemini extensions install https://github.com/chadixearth/gorus` (the release archives include the binary). **Claude Desktop** (macOS, Windows): download [`gorus.mcpb`](https://github.com/chadixearth/gorus/releases/latest/download/gorus.mcpb) and open it. **Cursor and VS Code**: use the buttons below. gorus is also listed in the official [MCP Registry](https://registry.modelcontextprotocol.io) as `io.github.chadixearth/gorus`.

[![Install in Cursor](https://cursor.com/deeplink/mcp-install-dark.svg)](https://cursor.com/install-mcp?name=gorus&config=eyJjb21tYW5kIjoiZ29ydXMiLCJhcmdzIjpbIm1jcCJdfQ%3D%3D) [![Install in VS Code](https://img.shields.io/badge/VS_Code-Install_MCP_Server-0098FF?style=for-the-badge&logo=visualstudiocode&logoColor=white)](https://vscode.dev/redirect?url=vscode%3Amcp%2Finstall%3F%7B%22name%22%3A%22gorus%22%2C%22command%22%3A%22gorus%22%2C%22args%22%3A%5B%22mcp%22%5D%7D)

<details>
<summary><strong>What an actual Claude Code / MCP session looks like</strong></summary>

Before touching auth code in a brand-new session, the agent calls `memory_search`:

```text
> memory_search(query="jwt signing auth", budget=800)

[ee626af0d370] decision #auth · 2026-12-08 · 1.00
Use RS256 JWTs in AuthService; HS256 leaked via a shared CI secret
[e487967edc1f] decision #auth · 2026-12-08 · 0.50 · linked by #auth
AuthService tokens expire after 15 minutes; refresh tokens rotate
```

~90 tokens spent instead of reading megabytes of notes or re-introducing HS256. After finishing the task, the agent saves one line with `memory_store` (~1 ms, automatically deduplicated).

</details>

<details>
<summary><strong>Drop-in MCP configs for Cursor, VS Code, Codex, Gemini CLI, OpenCode &amp; Docker</strong></summary>

Any client that speaks MCP over stdio works with `gorus mcp` (add `"-ns", "my-project"` to scope a workspace while still reading global memories, or `"-ns", "auto"` to name it after the git repository):

**Cursor (`.cursor/mcp.json`) / Claude Desktop / Windsurf:**
```json
{
  "mcpServers": {
    "gorus": {
      "command": "gorus",
      "args": ["mcp"]
    }
  }
}
```

**VS Code (`.vscode/mcp.json`):**
```json
{
  "servers": {
    "gorus": { "type": "stdio", "command": "gorus", "args": ["mcp"] }
  }
}
```

**OpenCode (`opencode.json`):**
```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "servers": {
      "gorus": { "type": "local", "command": ["gorus", "mcp"] }
    }
  }
}
```

**Codex (`~/.codex/config.toml`):**
```toml
[mcp_servers.gorus]
command = "gorus"
args = ["mcp"]
```

**Gemini CLI (`~/.gemini/settings.json`):**
```json
{
  "mcpServers": {
    "gorus": {
      "command": "gorus",
      "args": ["mcp"]
    }
  }
}
```

**Docker (no local binary needed):**
```json
{
  "mcpServers": {
    "gorus": {
      "command": "docker",
      "args": ["run", "-i", "--rm", "-v", "${HOME}/.gorus:/data", "ghcr.io/chadixearth/gorus"]
    }
  }
}
```

See [GUIDE.md](GUIDE.md#4-connect-it-to-claude-code-and-other-agents) for `CLAUDE.md` instructions and project namespaces.

</details>

To update later, re-run the installer, run `go install` again, or download the new binary; **Watch → Custom → Releases** on GitHub tells you when there is one.

## Automatic recall (Claude Code hooks)

An MCP server helps only when the agent remembers to call it. `gorus hook` removes that step. Claude Code runs it on every prompt; gorus searches memory with the prompt and adds the memories that clear a relevance floor (at most 3, about 300 tokens) before Claude reads it. When nothing matches, the hook prints nothing, so "yes" or "run the tests" costs no tokens. At session start it adds a one-line note that the memory exists. It never blocks a prompt.

Saving works the same way. When a turn ends after real work (5 file edits, or a commit) and the agent stored no memory since, the `Stop` hook asks it once to store one dense line, or nothing if nothing is worth keeping. gorus does not run a model to pull facts out of the chat, as Mem0 does: the agent that did the work picks the one line, so the store stays small. `GORUS_NUDGE=0` turns this off.

The plugin above sets it up. To do it by hand, add this to `~/.claude/settings.json`:

```json
{
  "hooks": {
    "UserPromptSubmit": [{ "hooks": [{ "type": "command", "command": "gorus hook" }] }],
    "SessionStart": [{ "hooks": [{ "type": "command", "command": "gorus hook" }] }],
    "Stop": [{ "hooks": [{ "type": "command", "command": "gorus hook" }] }]
  }
}
```

What Claude sees with the prompt *"why does the stemmer strip plurals before -ing? I'm changing the tokenizer"*:

```text
gorus: memories from earlier sessions that match this prompt
[bd0d492a16fe] lesson @gorus #gorus #search · 2026-12-07 · 1.00
Stemmer strips plurals before -ing/-ed so 'embeddings' and 'embedding' share a stem; the earlier order broke tag matches (fixed in 1ee525c)
```

The floor is an absolute score, not a rank: `match` counts the prompt's words found in a memory, weighted by how rare they are, after dropping request words such as "fix", "check" or "please". An unrelated prompt therefore gets nothing, rather than the closest bad match. Measured with `gorus eval`: the 140 answerable queries of the bundled set were wrapped in three prompt styles, and 50 prompts the store cannot answer were added:

| prompt style | prompts that got a relevant memory | added memories that were relevant | unrelated prompts that got anything |
|---|---|---|---|
| bare query: `jwt signing` | 66% | 92-94% | 0 of 50 |
| sentence: `can you check: jwt signing? I want to be sure ...` | 66% | 92-94% | 0 of 50 |
| chatty request: `I'm picking up the task where we left off. jwt signing. Read the relevant code, make the fix ...` | 66% | 74% | 0-2 of 50 |

The ranges cover the built-in hashing embedder and potion-base-8M. The hook would rather add nothing than add noise: a third of the answerable prompts get no memory, and the agent can still call `memory_search` for those. With 10,000 memories a call takes 66-80 ms on the benchmark laptop, process start included. `-ns auto` scopes memories to the current git repository; `-min 3` adds fewer, surer memories. Details are in [GUIDE.md](GUIDE.md#automatic-recall-with-hooks).

## Architecture

```mermaid
flowchart LR
  Agents["Claude Code · Cursor · Codex · CLI"] -->|"stdio MCP / CLI / prompt hook"| Router["gorus (static Go binary, 0 deps)"]
  subgraph Engine["Hybrid retrieval & index"]
    BM25["BM25 lexical\n(camelCase/snake_case + tags)"]
    Vec["Two-stage vectors\n(4-bit popcount -> int8 rerank)"]
    Graph["Rule-based entity graph\n(identifiers, paths, #tags)"]
    Fuse["Relative-score fusion\n+ recency + focus clip"]
    BM25 --> Fuse
    Vec --> Fuse
    Graph --> Fuse
  end
  Router --> BM25
  Router --> Vec
  Router --> Graph
  Fuse -->|"~285 tokens (budgeted)"| Agents
  Router <-->|"OS file lock + tail replay"| Log["~/.gorus/memories.jsonl\n(plain-text source of truth)"]
  Router <-->|"CRC-32C validated cache"| Snap["~/.gorus/index.snap"]
```

## Features

- **Zero external dependencies**: pure Go standard library (`go.mod` has zero `require` entries) compiled into one ~7 MB static binary.
- **Automatic recall for Claude Code**: `gorus hook` adds the memories that match each prompt, judged by an absolute relevance floor, and nothing when none does. On the bundled eval, unrelated prompts got nothing in 298 of 300 runs.
- **Installs where you work**: Claude Code plugin, Gemini CLI extension, Claude Desktop bundle (`.mcpb`), the official MCP Registry, Homebrew, Docker and one-line installers.
- **Per-repository memory**: `-ns auto` names the namespace after the git repository you are in (read from its `origin` remote, so clones and worktrees share it), so one global setup keeps projects apart.
- **Hybrid retrieval**: BM25 keyword search plus vector similarity, fused by relative score (outperformed RRF on the bundled eval).
- **Entity graph without an LLM**: identifiers (`AuthService`, `billing_gateway`), paths, acronyms, names and tags are extracted with deterministic rules, and search appends linked memories (`linked by #auth`).
- **Token-lean output**: long memories are sentence-clipped to matching terms and capped by a token budget (`800` default; top 5 averages `~285` tokens), not a raw file dump.
- **Dedup on write**: identical or near-identical memories in a namespace are merged (newest wording wins, tags combine).
- **Multi-process safe MCP + CLI**: several agents and CLI commands can share one store simultaneously via OS file locks; a CLI write shows up in a running MCP server immediately without a restart.
- **Pluggable embedders**: built-in hashing embedder by default; a pure-Go Model2Vec static model (`gorus model pull minishlab/potion-base-8M`, 7.6 MiB int8, microseconds per memory, `0.9999` cosine match to Python `model2vec`); or any OpenAI-compatible `/v1/embeddings` endpoint (Ollama, LM Studio, OpenAI).

## How gorus compares with other agent memory tools

| | gorus | Built-in `MEMORY.md` | Mem0 | Zep / Graphiti | Letta (MemGPT) | MCP reference memory | graphify |
|---|---|---|---|---|---|---|---|
| Runtime | 1 static Go binary (0 deps) | Plain Markdown files | Python / TS SDK or hosted | Python + graph DB or hosted | Python agent server | Node.js (`npx`) | Python tool |
| Needs LLM on write | no | no | yes (extraction) | yes (extraction) | yes (agent self-edit) | no | yes (extraction) |
| Storage | 1 plain-text JSONL file | Many `.md` files | Vector store | Graph DB | Database | 1 JSONL file | Generated graph files |
| Search | BM25 + vector + entity graph, token-budgeted | Full file read / grep | Vector (+ optional graph) | Graph + semantic + keyword | Agent-driven | Substring match on entities | Graph queries & reports |
| Fully offline | yes | yes | with local models | with local models | with local models | yes | with local models |

Comparison as of December 2026; the other projects change quickly, so check their docs and open an issue if a cell is out of date. See the [full comparison breakdown](https://chadixearth.github.io/gorus/vs-mem0/).

The short version: gorus is for an always-on memory an agent reads and writes every session, where each write costs about a millisecond and nothing leaves the machine. Pick a hosted or LLM-extracting system when you want the model to decide what to remember for you.

graphify builds a knowledge graph of a whole corpus (code, docs, papers) with LLM extraction, community detection and HTML reports: a heavy, one-off analysis. gorus is the opposite trade: a small, always-on memory an agent reads and writes every session, where each write costs about a millisecond and each search a millisecond or two. Use graphify to understand a codebase and gorus to remember decisions about it.

## Structure

```
cmd/gorus/main.go        CLI (add, search, related, forget, list, import, export, stats, compact, reembed, mcp, hook, eval, bench, model)
cmd/gorus/hook.go        Claude Code hook: matching memories for each prompt, a note at session start
cmd/gorus/bench.go       synthetic speed benchmark
cmd/gorus/eval.go        retrieval-quality eval with ablations and the auto-recall table (testdata/eval: 240 memories, 150 labelled queries)
cmd/gorus/model.go       model pull/use/list
internal/mem/text.go     tokenizer (ASCII fast path, camelCase/snake_case split, stemming, stopwords) + entities
internal/mem/embed.go    hashing embedder, HTTP embedder, int8 + ternary quantization, unrolled dot product
internal/mem/static.go   Model2Vec static embedder: BERT WordPiece + int8 lookup table, safetensors converter
internal/mem/store.go    append-only JSONL log, in-memory index, dedup, OS file lock, compaction
internal/mem/snapshot.go binary index snapshot, validated by CRC-32C of the log prefix it covers
internal/mem/search.go   BM25, two-stage vector search, fusion, diversity, graph expansion, focus clipping
internal/mem/recall.go   prompt-to-query cleanup and the absolute relevance floor used by the hook
internal/mem/importer.go import .md (Claude memory frontmatter aware), .txt, .jsonl
internal/mcp/server.go   MCP JSON-RPC over stdio: memory_search/store/forget/related/get/stats
plugins/gorus/           Claude Code plugin (MCP server + hooks), listed by .claude-plugin/marketplace.json
gemini-extension.json    Gemini CLI extension manifest; packaging/mcpb/ holds the Claude Desktop bundle manifest
```

Storage is one file, `~/.gorus/memories.jsonl` (set `GORUS_HOME` to move it). Each write appends a line; overwritten and deleted lines are removed by `gorus compact`, which also runs on its own once the log is mostly dead lines. The log is plain text: you can read, grep or back it up.

Full documentation: **[GUIDE.md](GUIDE.md)** (install, Claude Code setup, every command and MCP tool, embedders, import, maintenance, eval, troubleshooting).

## Build from source

```bash
go build -trimpath -ldflags "-s -w" -o bin/gorus ./cmd/gorus       # macOS / Linux
go build -trimpath -ldflags "-s -w" -o bin/gorus.exe ./cmd/gorus   # Windows
go test ./...
```

## Use

```bash
gorus add "Use RS256 JWTs in AuthService; HS256 leaked via a shared CI secret" -kind decision -tags auth -imp 5
gorus search "jwt signing" -k 5 -budget 400
gorus related da8a
gorus import ~/.claude/projects/<project>/memory -ns myproject
gorus stats
```

### Claude Code (MCP)

```bash
claude mcp add gorus --scope user -- gorus mcp
```

To scope a project, add `-ns <project>`, or `-ns auto` for the name of the project's git repository (Claude Code passes the project folder in `CLAUDE_PROJECT_DIR`). A namespaced server searches its own namespace plus global memories and writes to its namespace. `GORUS_NS=auto` in the environment does the same for the server and the hook at once.

### Semantic embeddings (recommended)

```bash
gorus model pull minishlab/potion-base-8M   # 30 MB download, stored as a 7.6 MiB int8 file; becomes the active embedder
gorus model use hash                        # switch back
```

Existing memories need nothing after a switch: the built-in and model embedders compute their vectors when the store loads.

```bash
gorus eval -emb hash,model:potion-base-8M   # compare them on the bundled eval
```

Model2Vec models are a token lookup table distilled from a sentence transformer, so inference is tokenize + average: no GPU, no ONNX runtime, no Python. The Go port matches the official `model2vec` package to cosine 0.9999 on every test string (`TestStaticMatchesReference`). Only uncased BERT-WordPiece models are accepted (the potion family is).

An HTTP embedder still works: set `GORUS_EMBED_URL` (and `GORUS_EMBED_MODEL`, `GORUS_EMBED_KEY`), then run `gorus reembed` once for the memories already stored. Its vectors are kept in the log so a reload makes no network calls. `GORUS_EMBEDDER` overrides the saved choice (`hash`, `http`, `model:<name or path>`).

## How it is fast

Deep dive: [Architecture & internals](https://chadixearth.github.io/gorus/architecture/).

- **Two-stage vector search.** Every vector is kept as int8 (per-vector scale) and as sign bits of its strong dimensions (`|x| > mean |x|`). The query keeps 4-bit magnitudes split into bit-planes, so the prefilter computes `sum(q * sign(d))` with popcounts over 64 dimensions at a time (asymmetric quantization: the query is scored once and can afford precision the corpus cannot). The best `max(256, 1% of the store)` candidates are rescored exactly against int8. Swept on 20k memories: the prefilter keeps the exact top 10 in 99.5% of queries (sign bits of both sides: 87%).
- **Index snapshot.** `index.snap` holds the built index (postings, entities, quantized vectors). It is trusted only if the log still starts with the exact bytes it covers (CRC-32C), then the log tail is replayed. A stale, foreign or truncated snapshot is ignored.
- **Writes skip the reread.** The writer holds an OS file lock and applies its own records in memory; other processes see them through the log tail.
- **Query IDF weighting** for the hashing embedder: rare query words steer the vector more than common ones; documents need no re-indexing.
- **Focus clipping.** Long memories are cut to the sentences containing query terms before the token budget is applied.

## Retrieval quality

`gorus eval -emb hash,model:potion-base-8M -ablate -v` runs 150 labelled queries over 240 memories written with near-duplicate distractors in each topic (keyword, paraphrase, identifier, typo, question, multi-answer and no-answer queries). Default settings, top 10:

| embedder | R@1 | R@5 | MRR@10 | paraphrase R@5 | tokens / query (top 5) |
|---|---|---|---|---|---|
| hash-512 (built in) | 74.3% | 79.0% | 0.766 | 17.1% | 285 |
| potion-base-8M | 76.4% | 84.3% | 0.800 | 37.1% | 284 |
| potion-retrieval-32M | 77.1% | 83.7% | 0.804 | 37.1% | 285 |

With potion-base-8M, identifier, keyword and multi-answer queries are at 100% R@5, typos at 100% and questions at 100%. Paraphrases with no shared words stay the weak spot for a static model. potion-retrieval-32M scores about the same at four times the size (31.7 MiB), which is why the 8M model is the one recommended.

The same run ends with the auto-recall table for the hook (see [Automatic recall](#automatic-recall-claude-code-hooks)).

Tried and dropped because they lost on this eval: hash+semantic hybrid vectors (MRR 0.794), BM25 weight scaled by query coverage (MRR 0.784 to 0.795), and a relevance gate for unanswerable queries. The gate emptied 6 of 10 no-answer queries but cost 6 points of R@5, so it is not on by default. RRF fusion lost to relative score fusion (0.786 against 0.800). Query IDF, tag weight 2 and BM25 weight 0.5 stayed: with potion-base-8M no alternative beats them on both R@5 and MRR. With the built-in hashing embedder a higher BM25 weight scores slightly better (0.7: MRR 0.781; BM25 alone: 0.782), so its vectors add little beyond keywords on this set.

## Benchmarks

Ryzen 5 7535HS, Windows 11, `gorus bench` with the hashing embedder. The memories are synthetic with a deliberately small vocabulary, which makes near-ties common (a hard case for the prefilter):

| memories | bulk insert | load from log | load from snapshot | single add (with dedup) | search p95 / p99 | exact scan p99 | recall@5 |
|---|---|---|---|---|---|---|---|
| 10,000 | 131 ms (77k/s) | 130 ms | 26 ms | 1.2 ms | 5.5 ms / 9.0 ms | 9.5 ms | 98.6% |
| 100,000 | 1.41 s (71k/s) | 1.44 s | 354 ms | 3.5 ms | 9.4 ms / 10.7 ms | 15.8 ms | 98.8% |

At 100k the two-stage search (p50 7.0 ms) agrees with an exact scan (p50 10.2 ms) on 86.7% of top-5 slots; the near-ties it swaps do not change recall@5. Search runs a full hybrid query with graph expansion, not only the vector stage.

## FAQ

### What is gorus?
gorus is a local, long-term memory store for AI agents. It runs as an MCP server (stdio) and as a CLI over the same file. Agents save short memories such as decisions, lessons and facts, then recall the relevant ones in later sessions with hybrid keyword, vector and entity-graph search. It is written in pure Go (zero external dependencies) and ships as one static binary.

### How do I give Claude Code long-term memory?
Install gorus, then run `claude mcp add gorus --scope user -- gorus mcp`. Claude Code gets the tools `memory_search`, `memory_store`, `memory_forget`, `memory_related`, `memory_get` and `memory_stats`. Add a line to your `CLAUDE.md` telling it to search memory before non-trivial work and store one line after it. [GUIDE.md](GUIDE.md#claude-code) has a ready-made snippet.

### Does gorus need an API key, a GPU or Python?
No. The default hashing embedder is built in, and the optional Model2Vec model (`gorus model pull minishlab/potion-base-8M`, 7.6 MiB) runs in pure Go on the CPU in microseconds per memory. You can point it at an OpenAI-compatible embeddings endpoint (Ollama, LM Studio, OpenAI) if you want, but nothing requires one.

### How is gorus different from Mem0?
Mem0 uses an LLM to extract and update memories and stores them in a vector database, either in your Python or TypeScript app or as a hosted service. gorus calls no LLM: the agent writes the memory text itself, and gorus indexes it in a local file with BM25, quantized vectors and a rule-based entity graph. That makes writes about a millisecond and fully offline.

### Can several agents or processes share one memory store?
Yes. All processes use the same log file, guarded by an OS file lock. A memory written by the CLI or by another agent shows up in a running MCP server without a restart. Namespaces (`-ns <project>`) keep projects apart while still sharing global memories.

### Where are memories stored, and can I read them?
In one plain-text file, `~/.gorus/memories.jsonl` (set `GORUS_HOME` to move it). Each write appends a line, so you can read, grep, diff or back it up with ordinary tools. `gorus export -o backup.jsonl` writes the live memories and `gorus import backup.jsonl` restores them with their ids and dates; `gorus compact` removes overwritten and deleted lines.

### What happens when a fact changes?
Store the new fact with `supersedes` set to the old memory's id (`gorus add -supersedes <id> "..."` on the command line). The old memory stays in the log, marked as outdated and pointing to its replacement, so the history is kept, but search, the hook and `list` no longer return it. `memory_search` with `history: true` (or `gorus search -history`) shows it again. When a new memory shares most of its rare words with an existing one, `memory_store` names that memory in its reply, so the agent can mark it outdated.

### Can I import my existing Claude Code memory files?
Yes. `gorus import ~/.claude/projects/<project>/memory -ns <project>` reads Markdown memory files (frontmatter aware), plain text and JSONL. Exact duplicates are skipped on import, so running it twice is safe.

### How fast is it, and how many memories can it hold?
On a Ryzen 5 7535HS laptop, a full hybrid search over 100,000 memories has a p95 latency of 9.4 ms, and a single write with dedup takes 3.5 ms. A 100,000-memory store loads from its index snapshot in 354 ms. See [Benchmarks](#benchmarks).

### Which MCP clients does gorus work with?
Any client that launches stdio MCP servers: Claude Code, Claude Desktop, Cursor, VS Code, Windsurf, Codex, Gemini CLI, OpenCode and others. It supports MCP protocol versions 2024-11-05, 2025-03-26, 2025-06-18 and 2025-11-25, and it is published in the official MCP Registry as `io.github.chadixearth/gorus`.

### Can gorus add memories to Claude Code prompts automatically?
Yes. `gorus hook` is a Claude Code hook for `UserPromptSubmit`, `SessionStart` and `Stop`. It searches memory with each prompt and adds only the memories that clear a relevance floor (by default at most 3, about 300 tokens), with no tool call. When nothing is relevant it prints nothing, and it never blocks a prompt. The plugin (`/plugin marketplace add chadixearth/gorus`, then `/plugin install gorus@gorus`) sets it up together with the MCP server.

### How do I install gorus in Gemini CLI or Claude Desktop?
Gemini CLI: `gemini extensions install https://github.com/chadixearth/gorus`. The release archives include the binary, so nothing else is needed. Claude Desktop on macOS or Windows: download `gorus.mcpb` from the [latest release](https://github.com/chadixearth/gorus/releases/latest) and open it.

## Contributing

Issues and pull requests are welcome ([CONTRIBUTING.md](CONTRIBUTING.md), [Code of Conduct](CODE_OF_CONDUCT.md)). Run `go vet ./...` and `go test ./...` before sending a change, and `gorus eval` if it touches retrieval.

If gorus saves you tokens or keeps your agents from repeating old mistakes, **a GitHub star** helps other developers find it.

## Citation and license

If you use gorus in research or a write-up, cite it with the "Cite this repository" button (from [CITATION.cff](CITATION.cff)). gorus is released under the [MIT License](LICENSE).
