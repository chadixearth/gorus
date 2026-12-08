# gorus

Fast local memory for AI agents. One static Go binary with no dependencies, no Python, no model download and no database server.

- **Hybrid retrieval**: BM25 keyword search plus vector similarity, fused by relative score.
- **Entity graph**: identifiers, paths, acronyms, names and tags are pulled out of every memory with plain rules (no LLM), and search adds linked memories ("linked by billinggateway").
- **Token-lean output**: results are compact and capped by a token budget, so recall costs a few hundred tokens, not a file dump.
- **Dedup on write**: identical or near-identical memories in a namespace are merged (newest wording wins, tags are combined).
- **MCP server** (stdio) and a CLI over the same store. Several processes can share one store: a CLI write shows up in a running MCP server without a restart.
- **Pluggable embedder**: a built-in hashing embedder by default; a Model2Vec static model (`gorus model pull`, 7.6 MiB, pure Go inference, microseconds per memory) for paraphrase matching; or any OpenAI-compatible `/v1/embeddings` endpoint (Ollama, LM Studio, OpenAI).

## How it compares with graphify

graphify builds a knowledge graph of a whole corpus (code, docs, papers) with LLM extraction, community detection and HTML reports: a heavy, one-off analysis. gorus is the opposite trade: a small, always-on memory an agent reads and writes every session, where each write costs about a millisecond and each search a millisecond or two. Use graphify to understand a codebase and gorus to remember decisions about it.

## Structure

```
cmd/gorus/main.go        CLI (add, search, related, forget, list, import, export, stats, compact, reembed, mcp, eval, bench, model)
cmd/gorus/bench.go       synthetic speed benchmark
cmd/gorus/eval.go        retrieval-quality eval with ablations (testdata/eval: 240 memories, 150 labelled queries)
cmd/gorus/model.go       model pull/use/list
internal/mem/text.go     tokenizer (ASCII fast path, camelCase/snake_case split, stemming, stopwords) + entities
internal/mem/embed.go    hashing embedder, HTTP embedder, int8 + ternary quantization, unrolled dot product
internal/mem/static.go   Model2Vec static embedder: BERT WordPiece + int8 lookup table, safetensors converter
internal/mem/store.go    append-only JSONL log, in-memory index, dedup, OS file lock, compaction
internal/mem/snapshot.go binary index snapshot, validated by CRC-32C of the log prefix it covers
internal/mem/search.go   BM25, two-stage vector search, fusion, diversity, graph expansion, focus clipping
internal/mem/importer.go import .md (Claude memory frontmatter aware), .txt, .jsonl
internal/mcp/server.go   MCP JSON-RPC over stdio: memory_search/store/forget/related/get/stats
```

Storage is one file, `~/.gorus/memories.jsonl` (set `GORUS_HOME` to move it). Each write appends a line; superseded and deleted lines are removed by `gorus compact`, which also runs on its own once the log is mostly dead lines. The log is plain text: you can read, grep or back it up.

Full documentation: **[GUIDE.md](GUIDE.md)** (install, Claude Code setup, every command and MCP tool, embedders, import, maintenance, eval, troubleshooting).

## Build

```
go build -trimpath -ldflags "-s -w" -o bin/gorus.exe ./cmd/gorus
go test ./...
```

## Use

```
gorus add "Use RS256 JWTs in AuthService; HS256 leaked via a shared CI secret" -kind decision -tags auth -imp 5
gorus search "jwt signing" -k 5 -budget 400
gorus related da8a
gorus import ~/.claude/projects/<project>/memory -ns myproject
gorus stats
```

### Claude Code (MCP)

```
claude mcp add gorus -- C:\path\to\gorus.exe mcp
```

To scope a project, add `-ns <project>`. A namespaced server searches its own namespace plus global memories and writes to its namespace.

### Semantic embeddings (recommended)

```
gorus model pull minishlab/potion-base-8M   # 30 MB download, stored as a 7.6 MiB int8 file; becomes the active embedder
gorus reembed                               # re-vectorize existing memories
gorus model use hash                        # switch back
```

Model2Vec models are a token lookup table distilled from a sentence transformer, so inference is tokenize + average: no GPU, no ONNX runtime, no Python. The Go port matches the official `model2vec` package to cosine 0.9999 on every test string (`TestStaticMatchesReference`). Only uncased BERT-WordPiece models are accepted (the potion family is).

An HTTP embedder still works: set `GORUS_EMBED_URL` (and `GORUS_EMBED_MODEL`, `GORUS_EMBED_KEY`). Its vectors are stored in the log so a reload makes no network calls. `GORUS_EMBEDDER` overrides the saved choice (`hash`, `http`, `model:<name or path>`).

## How it is fast

- **Two-stage vector search.** Every vector is kept as int8 (per-vector scale) and as sign bits of its strong dimensions (|x| > mean |x|). The query keeps 4-bit magnitudes split into bit-planes, so the prefilter computes sum(q * sign(d)) with popcounts over 64 dimensions at a time (asymmetric quantization: the query is scored once and can afford precision the corpus cannot). The best max(256, 1% of the store) candidates are rescored exactly against int8. Swept on 20k memories: the prefilter keeps the exact top 10 in 99.5% of queries (sign bits of both sides: 87%).
- **Index snapshot.** `index.snap` holds the built index (postings, entities, quantized vectors). It is trusted only if the log still starts with the exact bytes it covers (CRC-32C), then the log tail is replayed. A stale, foreign or truncated snapshot is ignored.
- **Writes skip the reread.** The writer holds an OS file lock and applies its own records in memory; other processes see them through the log tail.
- **Query IDF weighting** for the hashing embedder: rare query words steer the vector more than common ones; documents need no re-indexing.
- **Focus clipping.** Long memories are cut to the sentences containing query terms before the token budget is applied.

## Retrieval quality

`gorus eval -emb hash,model:potion-base-8M -ablate -v` runs 150 labelled queries over 240 memories written with near-duplicate distractors in each topic (keyword, paraphrase, identifier, typo, question, multi-answer and no-answer queries). Default settings, top 10:

| embedder | R@1 | R@5 | MRR@10 | paraphrase R@5 | tokens / query (top 5) |
|---|---|---|---|---|---|
| hash-512 (built in) | 75.0% | 79.0% | 0.769 | 17.1% | 285 |
| potion-base-8M | 76.4% | 84.3% | 0.800 | 37.1% | 286 |
| potion-retrieval-32M | 76.4% | 81.5% | 0.794 | 28.6% | 282 |

With potion-base-8M, identifier, keyword and multi-answer queries are at 100% R@5, typos at 100% and questions at 100%. Paraphrases with no shared words stay the weak spot for a static model.

Tried and dropped because they lost on this eval: hash+semantic hybrid vectors (MRR 0.794), BM25 weight scaled by query coverage (MRR 0.784 to 0.795), and a relevance gate for unanswerable queries. The gate emptied 6 of 10 no-answer queries but cost 6 points of R@5, so it is not on by default. RRF fusion lost to relative score fusion (0.788 against 0.800). Query IDF, tag weight 2 and BM25 weight 0.5 stayed because they did not lose.

## Benchmarks

Ryzen 5 7535HS, Windows 11, `gorus bench` with the hashing embedder. The memories are synthetic with a deliberately small vocabulary, which makes near-ties common (a hard case for the prefilter):

| memories | bulk insert | load from log | load from snapshot | single add (with dedup) | search p95 / p99 | exact scan p99 | recall@5 |
|---|---|---|---|---|---|---|---|
| 10,000  | 131 ms (77k/s)  | 130 ms | 26 ms  | 1.2 ms | 5.5 ms / 9.0 ms | 9.5 ms  | 98.6% |
| 100,000 | 1.41 s (71k/s)  | 1.44 s | 354 ms | 3.5 ms | 9.4 ms / 10.7 ms | 15.8 ms | 98.8% |

At 100k the two-stage search (p50 7.0 ms) agrees with an exact scan (p50 10.2 ms) on 86.7% of top-5 slots; the near-ties it swaps do not change recall@5. Search runs a full hybrid query with graph expansion, not only the vector stage.
