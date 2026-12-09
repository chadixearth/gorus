# Contributing to gorus

Contributions, bug reports, eval cases and documentation improvements are welcome.

## Design principles

Before opening a large PR, keep these project invariants in mind:

1. **Zero external Go dependencies:** `go.mod` stays pure Go standard library (`0` `require` lines), minimum Go `1.22`.
2. **Local-first & offline by default:** no background network calls, no telemetry, no required LLM on write.
3. **Measure retrieval changes:** any change to tokenization, BM25, quantization, fusion, or graph expansion must be checked against `gorus eval` and should not regress R@5 or MRR@10 without a clear reason.
4. **Data safety first:** `memories.jsonl` is the user's source of truth; never silently drop unreadable lines or corrupt concurrent writes.

## Local workflow

```bash
go vet ./...
go test -race ./...
gofmt -l .
```

If you change retrieval or indexing logic, also run:

```bash
go run ./cmd/gorus eval -ablate
go run ./cmd/gorus bench -n 10000
```

## Pull requests

- Keep PRs focused on one bug fix or improvement.
- Add or update unit tests in `internal/mem/*_test.go` or `internal/mcp/*_test.go`.
- If you change CLI flags, MCP tools, or storage behavior, update `README.md`, `GUIDE.md` and `CHANGELOG.md` in the same PR, then run `sh scripts/gen-llms-full.sh` (CI checks that `docs/llms-full.txt` matches them).
