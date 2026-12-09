# gorus: complete guide

gorus is a long-term memory for AI agents: one Go binary that stores short notes ("memories"), finds them again by keyword and meaning, and serves them to Claude Code (or any MCP client) in a few hundred tokens.

Contents

1. [Install](#1-install)
2. [Five-minute tour](#2-five-minute-tour)
3. [Concepts](#3-concepts)
4. [Connect it to Claude Code and other agents](#4-connect-it-to-claude-code-and-other-agents)
5. [Choose an embedder](#5-choose-an-embedder)
6. [Command reference](#6-command-reference)
7. [MCP tool reference](#7-mcp-tool-reference)
8. [Writing good memories](#8-writing-good-memories)
9. [Importing what you already have](#9-importing-what-you-already-have)
10. [Storage, backup and maintenance](#10-storage-backup-and-maintenance)
11. [Measuring quality and speed](#11-measuring-quality-and-speed)
12. [Environment variables](#12-environment-variables)
13. [Troubleshooting](#13-troubleshooting)
14. [Updating](#14-updating)

---

## 1. Install

**Homebrew (macOS / Linux):**

```bash
brew install chadixearth/tap/gorus
```

**One-line install (no Go needed; SHA-256 verified against `checksums.txt`):**

```bash
# macOS / Linux (installs to ~/.local/bin; override with GORUS_INSTALL_DIR)
curl -fsSL https://raw.githubusercontent.com/chadixearth/gorus/main/install.sh | sh
```

```powershell
# Windows PowerShell (installs to %LOCALAPPDATA%\Programs\gorus and adds it to user PATH)
irm https://raw.githubusercontent.com/chadixearth/gorus/main/install.ps1 | iex
```

**Prebuilt binary (manual).** Download the archive for your OS and CPU from [Releases](https://github.com/chadixearth/gorus/releases) (Windows, macOS, Linux; amd64 and arm64), unpack it, and put `gorus` on your `PATH`.

**With Go 1.22 or newer:**

```bash
go install github.com/chadixearth/gorus/cmd/gorus@latest
```

**With Docker (stdio MCP server):**

```bash
docker run -i --rm -v ~/.gorus:/data ghcr.io/chadixearth/gorus
```

**From source:**

```bash
git clone https://github.com/chadixearth/gorus.git
cd gorus
go build -trimpath -ldflags "-s -w" -o bin/gorus.exe ./cmd/gorus     # Windows
go build -trimpath -ldflags "-s -w" -o bin/gorus ./cmd/gorus         # macOS / Linux
go test ./...                                                       # optional
```

Put `bin/` on your `PATH`, or call the binary by its full path. The examples below write `gorus`.

Check it works:

```bash
gorus version
gorus stats
```

## 2. Five-minute tour

```bash
# store a few memories
gorus add "Use RS256 JWTs in AuthService; HS256 leaked once via a shared CI secret" -kind decision -tags auth,security -imp 5
gorus add "Postgres deadlocks on orders were fixed by locking rows in id order" -kind lesson -tags db
gorus add "Run integration tests with GORUS_HOME pointed at a temp dir" -kind pattern

# find them again
gorus search "jwt signing"
gorus search "database deadlock" -k 3 -json

# follow links and inspect
gorus list
gorus get da8a              # any unique 4+ character prefix of an id
gorus related da8a          # memories sharing identifiers, names or tags

# change your mind
gorus add "Use EdDSA JWTs in AuthService (RS256 keys were too slow to rotate)" -id da8a   # update in place
gorus forget da8a
```

Search output looks like this, and is what an agent receives:

```
[da8a1c02e9f4] decision #auth #security · 2026-12-07 · 1.00
Use RS256 JWTs in AuthService; HS256 leaked once via a shared CI secret
(1 hit, load 518µs, search 210µs)
```

The number after the date is the fused relevance score, from 0 to 1. It is relative to the best keyword and vector matches in the store, so read it as a ranking, not as a probability.

## 3. Concepts

| Concept | Meaning |
|---|---|
| **Memory** | A short text plus metadata: `id`, `kind`, `tags`, `importance` (1-5), `ns`, `source`, timestamps. |
| **Kind** | A free-form label. The conventions are `decision`, `lesson`, `pattern`, `fact`, `event`, `note`. Search can filter on it. |
| **Tags** | Labels that count twice in keyword scoring and link memories in the entity graph. `-tags` on search *requires* them. |
| **Importance** | 1-5. Above 3 nudges a memory up the ranking (+8% per step), below 3 down. Relevance still dominates. |
| **Namespace** (`ns`) | A partition, usually one per project. An empty namespace is global. A search with `-ns X` sees X plus global memories; the CLI with no `-ns` sees everything. |
| **Dedup** | On write, an identical text, or a near-identical one (cosine ≥ 0.92 with the hashing embedder) in the same namespace, updates the existing memory instead of adding one: the newest wording wins and the tags are merged. `-no-dedup` turns this off. |
| **Entities** | Identifiers (`refreshSession`, `billing_gateway`), paths, acronyms, proper nouns and `#tags`, pulled out by rules (no LLM). Search adds up to `-expand` memories that share rare entities with the top hits ("linked by authservice"). |
| **Recency** | Memories touched in the last weeks get up to +20%, fading with a 45-day time constant. |

How a search works:

1. **BM25** keyword scoring over stemmed words, split identifiers and tags.
2. **Vector similarity**: a fast bit-level prefilter over every memory, then an exact rescoring of the best candidates.
3. **Fusion**: both lists are scaled to their best score and mixed 50/50, then the recency and importance boost is applied.
4. **Diversity**: a result nearly identical to a better one is skipped.
5. **Graph expansion**: linked memories are appended.
6. **Rendering**: long memories are cut to the sentences that contain query words, and the whole answer is kept under the token budget.

## 4. Connect it to Claude Code and other agents

### Claude Code

The quickest setup is the plugin. It registers the MCP server and the two hooks described in [Automatic recall with hooks](#automatic-recall-with-hooks), and it runs `gorus` from your PATH, which must be version 0.2.0 or later (`gorus version`). Type this in Claude Code:

```text
/plugin marketplace add chadixearth/gorus
/plugin install gorus@gorus
```

To register only the MCP server, run this in a terminal (give the full path if `gorus` is not on your PATH):

```bash
claude mcp add gorus --scope user -- gorus mcp
```

Use one of the two. If you switch to the plugin, run `claude mcp remove gorus` so the server does not run twice.

One store per project:

```bash
claude mcp add gorus --scope user -- gorus mcp -ns my-project
claude mcp add gorus --scope user -- gorus mcp -ns auto      # the name of the project's git repository
```

With `-ns`, the server writes to that namespace and searches it plus global memories. `auto` uses the name of the project's git repository, read from its `origin` remote so that every clone and worktree shares one namespace (without a remote, the repository's folder name). Claude Code passes the project folder to the server in `CLAUDE_PROJECT_DIR`. Outside a repository it uses the folder name. Setting `GORUS_NS=auto` in your environment does the same for the plugin's server and the hook. Restart Claude Code, then run `/mcp`: `gorus` should be listed with six tools.

The server sends agents these instructions on connect: search before non-trivial work, then store **one** dense line after finishing. To make the habit explicit, add this to your `CLAUDE.md`:

```markdown
## Memory
- Before non-trivial work: `memory_search` with 2-5 keywords; use what it returns.
- After finishing: `memory_store` ONE line (kind: decision | lesson | pattern | fact | event) that keeps the why and names the commit/PR.
- Never store credentials.
```

### Automatic recall with hooks

An MCP server helps only when the agent decides to search. `gorus hook` searches for it. Claude Code runs the hook on three events:

- **UserPromptSubmit**: gorus searches memory with the prompt and adds the memories that clear a relevance floor: at most 3, about 300 tokens. When none does, it prints nothing, and the prompt costs no extra tokens.
- **SessionStart**: a one-line note, such as *"gorus long-term memory holds 240 memories (31 in namespace shop); memory_search finds them and memory_store saves new ones."* With a namespace set, it also lists the three most recent memories of that namespace.
- **Stop**: when the turn that just ended brought the work since the last `memory_store` to 5 file edits (Edit, Write, MultiEdit, NotebookEdit), or the turn ran `git commit`, the hook asks the agent to go on and store one dense line, or nothing if nothing is worth keeping. It asks once per stretch of work: a turn that starts past the threshold is not asked again, and storing a memory starts the count over. `-nudge 10` asks later; `-nudge 0` or `GORUS_NUDGE=0` turns it off. gorus does not run a model to extract facts from the conversation; the agent that did the work chooses the line, which keeps the store small.

The plugin installs all three hooks. To set them up by hand, add this to `~/.claude/settings.json` (or a project's `.claude/settings.json`):

```json
{
  "hooks": {
    "UserPromptSubmit": [{ "hooks": [{ "type": "command", "command": "gorus hook" }] }],
    "SessionStart": [{ "hooks": [{ "type": "command", "command": "gorus hook" }] }],
    "Stop": [{ "hooks": [{ "type": "command", "command": "gorus hook" }] }]
  }
}
```

| Flag | Default | Meaning |
|---|---|---|
| `-ns` | `$GORUS_NS` | Namespace to search, plus global memories; `auto` = the project's git repository |
| `-k` | 3 | Most memories added to one prompt |
| `-budget` | 300 | Token cap for what is added |
| `-min` | 2 | Relevance floor; raise it (3) for fewer, surer memories, lower it (1.5) for more |
| `-format` | `claude` for JSON input, else `text` | `claude` prints the hook JSON; `text` prints plain text |

**How the floor works.** Search ranks memories against each other, so something always comes first, even for "yes". The hook needs an absolute test instead. It drops request words from the prompt ("fix", "check", "run", "please", "tests", ...), searches with the rest, and computes `match` for each hit: the query words the memory contains, weighted by rarity, where 1 equals one word that 1 in 200 memories has. A memory is added when its `match` is at least `-min` and at least half of the best hit's. `gorus search -json` shows `match` for any query.

**Measured.** `gorus eval` ends with this table: each of the 140 answerable queries is wrapped in three prompt styles, and 50 prompts the store cannot answer are added:

| prompt style | kept (hash / potion-8M) | prec (hash / potion-8M) | unrelated (hash / potion-8M) |
|---|---|---|---|
| bare query: `jwt signing` | 65.7% / 65.7% | 94.3% / 91.7% | 0 / 0 of 50 |
| sentence: `can you check: jwt signing? I want to be sure before I change anything.` | 65.7% / 65.7% | 94.3% / 92.5% | 0 / 0 of 50 |
| chatty request: `I'm picking up the task where we left off. jwt signing. Read the relevant code, make the fix, and run the tests when you're done.` | 65.7% / 66.4% | 74.1% / 74.3% | 0 / 2 of 50 |

*kept* is the share of answerable prompts that got a relevant memory, *prec* the share of added memories that were relevant, and *unrelated* how many unanswerable prompts got anything at all. A third of the answerable prompts get nothing; the agent can still call `memory_search` for those.

**Speed.** Each call starts a process, loads the store and searches. With 10,000 memories that takes 66 ms with the hashing embedder and 80 ms with potion-base-8M on the benchmark laptop.

**Try it by hand.** The hook reads a Claude Code payload, or plain text, on stdin:

```bash
echo '{"hook_event_name":"UserPromptSubmit","prompt":"why did we move AuthService to RS256?"}' | gorus hook
echo "why did we move AuthService to RS256?" | gorus hook          # plain text in, plain text out
echo "why did we move AuthService to RS256?" | gorus hook -min 1   # see what sits just under the floor
```

The hook always exits 0, and any problem (a missing model, a damaged store) goes to stderr, so it can never block a prompt. To turn it off, disable the plugin (`/plugin disable gorus@gorus`) or remove the two entries from `settings.json`. In plain-text mode it works for any agent or script that can prepend text to a prompt.

### Claude Desktop

Download `gorus.mcpb` from the [latest release](https://github.com/chadixearth/gorus/releases/latest) and open it; Claude Desktop shows the six tools and installs the bundle (macOS on Intel or Apple Silicon, and Windows). The bundle carries its own binary and uses the same `~/.gorus` store as the CLI.

### Gemini CLI

```bash
gemini extensions install https://github.com/chadixearth/gorus
```

The extension registers `gorus mcp` and a short `GEMINI.md` with the search-before, store-after habit. Each release has an extension archive per platform that includes the binary, so gorus need not be installed first. `gemini extensions update gorus` updates it.

### Other MCP clients (Cursor, VS Code, Windsurf, Codex, OpenCode, ...)

Any client that runs stdio MCP servers works. The server command is `gorus mcp` (optionally `-ns <name>` or `-ns auto`). Most clients read an `mcpServers` block (Cursor, Claude Desktop, Windsurf, Gemini CLI):

```json
{
  "mcpServers": {
    "gorus": { "command": "C:\\path\\to\\bin\\gorus.exe", "args": ["mcp", "-ns", "my-project"] }
  }
}
```

VS Code (`.vscode/mcp.json`) uses a `servers` key with a type:

```json
{ "servers": { "gorus": { "type": "stdio", "command": "gorus", "args": ["mcp"] } } }
```

OpenCode (`opencode.json`) takes the command and its arguments as one array:

```json
{ "$schema": "https://opencode.ai/config.json", "mcp": { "servers": { "gorus": { "type": "local", "command": ["gorus", "mcp"] } } } }
```

Codex (`~/.codex/config.toml`):

```toml
[mcp_servers.gorus]
command = "gorus"
args = ["mcp"]
```

Supported MCP protocol versions: 2024-11-05, 2025-03-26, 2025-06-18 and 2025-11-25. gorus is published in the official MCP Registry as `io.github.chadixearth/gorus`.

### Several agents at once

Several processes can share one store. Writes take an OS file lock and append to the log; every reader picks up the new lines before its next search. A memory written from the CLI is visible to a running MCP server immediately, with no restart.

### Scripts and other tools

Use the CLI with `-json` for machine-readable output, or `gorus export` for the raw JSONL.

## 5. Choose an embedder

The embedder turns text into vectors for meaning-based matching. Keyword matching (BM25) works the same with all of them.

| Embedder | Setup | Strengths | Measured (eval MRR@10 / paraphrase R@5) |
|---|---|---|---|
| `hash` (default) | none | instant, offline, typo and identifier tolerant | 0.766 / 17% |
| `model:potion-base-8M` | `gorus model pull minishlab/potion-base-8M` | understands synonyms and rewording; 7.6 MiB; still microseconds per memory | **0.800 / 37%** |
| `http` | an OpenAI-compatible embeddings server | large neural models (Ollama, LM Studio, OpenAI) | not measured here |

**Recommended:** the static model.

```bash
gorus model pull minishlab/potion-base-8M   # downloads ~30 MB from Hugging Face, stores 7.6 MiB, makes it active
gorus model list                            # shows the active embedder and installed models
```

Switch at any time with `gorus model use hash`, `gorus model use model:potion-base-8M` or `gorus model use http`. The built-in and model embedders compute their vectors when the store loads, so memories already stored need nothing; only an HTTP embedder needs `gorus reembed` after you switch to it. Pass `-use=false` to `model pull` to download without switching. Only uncased BERT-WordPiece Model2Vec models are supported; the `minishlab/potion-*` family is. `potion-retrieval-32M` also works; it scores about the same on this eval (MRR@10 0.804, R@5 83.7%) at four times the size.

**HTTP embedder (Ollama example):**

```bash
ollama pull nomic-embed-text
set GORUS_EMBED_URL=http://127.0.0.1:11434/v1/embeddings      # PowerShell: $env:GORUS_EMBED_URL="..."
set GORUS_EMBED_MODEL=nomic-embed-text
gorus reembed
```

HTTP vectors are saved in the log, so reloads make no network calls. Set `GORUS_EMBED_KEY` for hosted APIs.

Which embedder wins: the `GORUS_EMBEDDER` env var, then `GORUS_EMBED_URL` (which means `http`), then the choice saved by `gorus model use` (in `$GORUS_HOME/embedder`), then `hash`.

## 6. Command reference

Flags can come before or after the positional arguments. Ids accept any unique prefix of 4+ characters.

| Command | What it does | Flags |
|---|---|---|
| `add <text>` / `add -` | Store a memory (`-` reads stdin). Prints the id. With `-id` it updates that memory: the text is replaced, flags you leave out keep their value, and an id that matches nothing is an error. | `-kind` `-tags a,b` `-imp 1-5` `-ns` `-id <update this>` `-src` `-no-dedup` |
| `search <query>` | Hybrid search. | `-k 5` `-ns` `-kind a,b` `-tags a,b` (required) `-budget 800` tokens (0 = unlimited) `-max 700` chars per memory (0 = full) `-expand 2` `-json` |
| `get <id>` | Full text and metadata of one memory. | |
| `related <id>` | Memories sharing entities or similar text. | `-k 5` `-ns` |
| `forget <id>...` | Delete memories. | |
| `list` | Newest first. | `-n 20` `-ns` `-kind` |
| `import <path>...` | Import `.md`, `.txt`, `.jsonl` files or folders. | `-ns` `-kind` `-chunk 1200` |
| `export` | Write every memory as JSONL (backup or migration), to stdout or to a file. | `-o <file>` |
| `stats` | Counts, index size, embedder, load time and source (log or snapshot). | |
| `compact` | Rewrite the log without overwritten or deleted lines. Outdated memories stay. | |
| `reembed` | Compute vectors for memories that have none: needed after switching to an HTTP embedder. | |
| `mcp` (alias `serve`) | Run the MCP stdio server. | `-ns` (default `$GORUS_NS`; `auto` = the project's git repository) |
| `hook` | Claude Code hook: reads the hook payload (or plain text) on stdin and prints the memories that match the prompt, a note at session start, or a request to store a memory at Stop. Always exits 0. See [Automatic recall with hooks](#automatic-recall-with-hooks). | `-ns` `-k 3` `-budget 300` `-min 2` `-nudge 5` `-format claude\|text` |
| `model pull <repo>` | Download and convert a Model2Vec model. | `-use=true` |
| `model use <spec>` | Set the active embedder: `hash`, `model:<name or path>`, `http`. | |
| `model list` | Active embedder and installed models. | |
| `eval` | Retrieval quality on a labelled set. | `-data testdata/eval` `-emb hash,model:potion-base-8M` `-ablate` `-v` |
| `bench` | Synthetic speed benchmark in a temporary store. | `-n 10000` `-q 500` |
| `version` | Print the version. | |

Examples:

```bash
echo "Long note from a file" | gorus add - -kind note -src notes.txt
gorus search "auth" -kind decision,lesson -tags security -k 10 -budget 0
gorus search "retry policy" -ns payments -json | jq '.[0].memory.text'
gorus list -n 50 -ns payments
```

## 7. MCP tool reference

| Tool | Arguments | Returns |
|---|---|---|
| `memory_search` | `query` (required), `k` (5), `kind`, `tags[]`, `ns`, `budget` (800), `expand` (2) | Compact text, one block per memory: `[id] kind #tags · date · score`, then the text |
| `memory_store` | `text` (required), `kind`, `tags[]`, `importance`, `ns`, `id` (to update: fields left out are kept, an unknown id is an error), `source` | The stored id, and whether it was merged into an existing memory |
| `memory_forget` | `id[]` (required) | What was deleted |
| `memory_related` | `id` (required), `k` (5), `ns` | Linked memories and the reason for each link |
| `memory_get` | `id` (required) | Full text and metadata |
| `memory_stats` | — | Counts per namespace and kind, index size, embedder |

`memory_search`, `memory_related`, `memory_get` and `memory_stats` are marked read-only; `memory_forget` is marked destructive, so clients can ask before running it.

## 8. Writing good memories

Retrieval can only return what was written. What works best:

- **One fact per memory, one line, with the why.** "Use RS256 for JWTs because HS256 shared a secret with CI" beats "auth stuff".
- **Name the things.** Include identifiers, file paths, service names and error codes (`ECONNRESET`, `src/lib/auth.ts`, `BillingGateway`). They become entities that link memories and are matched exactly.
- **Say where it came from.** Pass `source`: a commit, PR or file, so the memory can be checked later.
- **Use `kind` consistently**, so `-kind decision` finds every decision.
- **Update, don't pile up.** Pass `-id` (or `id`) to fix a memory's wording. Near-duplicates are merged automatically anyway.
- **Supersede when a fact changes.** "We moved from AWS to GCP" goes in a new memory with `supersedes` (`-supersedes` on the command line) set to the old memory's id. The old one is kept as history, marked outdated, and search skips it; `history: true` (`-history`) shows it. When a new memory looks like an existing one, `memory_store` names it in its reply so the agent can decide.
- **Forget stale facts.** A wrong memory is worse than none.
- **Never store secrets.** The log is plain text.

## 9. Importing what you already have

```bash
gorus import ~/.claude/projects/<project>/memory -ns my-project
gorus import docs/decisions notes.txt -kind note
gorus import old-export.jsonl
```

- `.md`: frontmatter is honoured (`name`, `description`, `type` becomes the kind), and long files are split at headings into chunks of up to `-chunk` characters. `MEMORY.md` index files are skipped.
- `.txt`: chunked by paragraph.
- `.jsonl`: one memory per line. A file from `gorus export` (or a copy of `memories.jsonl`) comes back as it was, with ids, dates, importance and source; a memory already in the store is replaced only by a newer version of itself. Files from other tools are read by field name: `text` / `content` / `memory` / `fact`, `tags`, `kind` / `type`, `ns`, `importance`. A line that is not JSON stops the import and is reported with its number.
- Dotfiles, `node_modules` and `vendor` are skipped. Re-importing is safe: exact duplicates are skipped.

## 10. Storage, backup and maintenance

Everything lives in `GORUS_HOME` (default `~/.gorus`):

| File | Purpose |
|---|---|
| `memories.jsonl` | The source of truth: an append-only log, one JSON record per line. Readable, greppable, diffable. |
| `index.snap` | A cache of the built index for fast startup. Safe to delete; it is rebuilt automatically. |
| `store.lock` | The cross-process write lock. |
| `unreadable-lines.txt` | Log lines gorus could not read (a hand edit gone wrong, a line cut short by a crash). Compaction moves them here instead of dropping them. To recover one, fix it, save it in a `.jsonl` file and `gorus import` that; otherwise delete the file. |
| `embedder` | The embedder chosen with `gorus model use`. |
| `models/*.gmodel` | Downloaded static models. |

- **Backup:** copy `memories.jsonl`, or run `gorus export -o backup.jsonl`. Restore with `gorus import backup.jsonl` into an empty `GORUS_HOME`; ids and dates are kept. Prefer `-o` to `> backup.jsonl`: Windows PowerShell 5.1 writes a redirect as UTF-16 (gorus can still import it).
- **Compaction:** updates and deletes append lines. `gorus compact` rewrites the log, and it runs on its own once dead lines outnumber live ones by about 2 to 1 (plus 2,000).
- **Snapshot:** written when a load had to replay 1,000+ lines over 1,000+ memories, and after compaction. It is used only if the log still begins with the exact bytes it was built from (CRC-32C check); otherwise it is ignored and the log is replayed.
- **Moving stores:** point `GORUS_HOME` anywhere, for example one folder per client project.

## 11. Measuring quality and speed

```bash
gorus eval                                         # active embedder, default settings
gorus eval -emb hash,model:potion-base-8M          # compare embedders
gorus eval -ablate -v                              # every technique switched off or tuned, plus the misses
gorus eval -data path/to/my-eval                   # your own set
gorus bench -n 100000                              # speed on synthetic data (temporary store)
```

Your own eval set is a folder with two files:

```jsonl
// corpus.jsonl
{"id": "m1", "text": "Use RS256 JWTs in AuthService ...", "kind": "decision", "tags": ["auth"]}
// queries.jsonl  (relevant: [] marks a question the store cannot answer)
{"q": "why did we drop HS256", "relevant": ["m1"], "type": "paraphrase"}
```

The metrics:

- **R@1, R@5**: share of relevant memories found at rank 1 and in the top 5.
- **MRR@10**: mean reciprocal rank of the first relevant hit.
- **none-top**: for no-answer queries, the mean top score and how many returned nothing.
- **tokens/q**: rendered size of the top 5.

Each embedder's results end with the **auto-recall** table for `gorus hook` (top 3, floor 2): *kept* (answerable prompts that got a relevant memory), *prec* (added memories that were relevant) and *unrelated* (unanswerable prompts, including 40 built-in off-topic ones, that got anything). [Automatic recall with hooks](#automatic-recall-with-hooks) shows the numbers.

## 12. Environment variables

| Variable | Default | Meaning |
|---|---|---|
| `GORUS_HOME` | `~/.gorus` | Store directory |
| `GORUS_NS` | empty | Default namespace for `gorus mcp` and `gorus hook`; `auto` = the project's git repository |
| `GORUS_EMBEDDER` | saved choice, else `hash` | `hash`, `http` or `model:<name or path>` |
| `GORUS_DIM` | 512 | Dimensions of the hashing embedder (64 or more) |
| `GORUS_EMBED_URL` | empty | OpenAI-compatible `/v1/embeddings` endpoint; selects `http` |
| `GORUS_EMBED_MODEL` | `nomic-embed-text` | Model name sent to that endpoint |
| `GORUS_EMBED_KEY` | empty | Bearer key for that endpoint |

After switching to an HTTP embedder, run `gorus reembed`. The built-in and model embedders (and a new `GORUS_DIM`) need nothing: their vectors are computed when the store loads.

## 13. Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `no memories matched` for a reworded question | The hashing embedder only matches shared words and character n-grams. Install the static model (section 5), add keywords to the query, or name the entity. |
| `loading model "...": ... (try: gorus model pull ...)` | The active embedder names a model that isn't installed: run the suggested `model pull`, or `gorus model use hash`. |
| `gorus stats` says memories are without vectors | You switched to an HTTP embedder: run `gorus reembed`. |
| `gorus stats` warns about unreadable log lines | A line in `memories.jsonl` is not valid JSON (a hand edit, or a write cut short by a crash). The other memories are unaffected. `gorus compact` moves such lines to `unreadable-lines.txt`. |
| An agent doesn't see `gorus` tools | Run `/mcp` in Claude Code; check the binary path in `claude mcp add`; run `gorus mcp` by hand. It should print `gorus <version> mcp: <home> ...` on stderr and wait for input. |
| Every search returns something, even nonsense | By design: scores are relative to the best match in the store, so the top hit scores high even when nothing really fits. Judge by content, use `-json` to see `sim` (vector cosine), `cov` (share of the query's rare words found) and `match` (the absolute score the hook uses), or filter with `-kind`/`-tags`. |
| The hook never adds anything | Check that it runs: `echo "<a prompt>" \| gorus hook -min 1` should print memories. A prompt needs a fairly rare word from a memory (a name, an identifier, a technical term) to clear the floor; lower `-min` to 1.5 for more. In Claude Code, `/hooks` lists the configured hooks. |
| The hook adds memories that do not fit | Raise the floor (`gorus hook -min 3`), or scope it to the project with `-ns auto`. |
| The log keeps growing | `gorus compact`. |
| Startup got slower | `gorus stats` shows `load ... from log` or `from snapshot`. A snapshot is written after large replays and after `compact`. |
| `id prefix ... is ambiguous` | Use more characters of the id. |

## 14. Updating

gorus does not check for updates on its own: it makes no network calls you did not ask for. To hear about new versions, open the [repository](https://github.com/chadixearth/gorus) and choose **Watch → Custom → Releases**. Check what you run with `gorus version`; the [Releases](https://github.com/chadixearth/gorus/releases) page lists what changed.

| Installed with | Update by |
|---|---|
| Homebrew | `brew upgrade chadixearth/tap/gorus` |
| `install.sh` / `install.ps1` | Re-run the install one-liner |
| `go install` | Run `go install github.com/chadixearth/gorus/cmd/gorus@latest` again |
| A binary from Releases | Download the new archive and replace the `gorus` file |
| Docker | `docker pull ghcr.io/chadixearth/gorus:latest` |
| A build from source | `git pull`, then build again |

On Windows, `install.ps1` can update gorus while Claude Code is open. A running program cannot be overwritten, so the installer renames the old `gorus.exe` (to `gorus.exe.old-...`), installs the new one, and deletes the old copy once nothing runs it, at the latest on the next install. Restart the agent afterwards so its MCP server starts from the new file. With any other method, close the programs running `gorus mcp` first.

Your memories are untouched: an update replaces the program, not `memories.jsonl`. If the index format changed, `index.snap` is rebuilt on the first load.
