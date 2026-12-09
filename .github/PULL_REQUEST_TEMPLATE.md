## What and why

<!-- One or two sentences: the problem and how this change solves it. Link the issue if there is one. -->

## Checks

- [ ] `go vet ./...` and `go test -race ./...` pass, `gofmt -l .` prints nothing
- [ ] Retrieval or indexing changed: `gorus eval -emb hash,model:potion-base-8M` before and after (paste both tables)
- [ ] CLI flags, MCP tools or storage changed: README.md, GUIDE.md and CHANGELOG.md updated, then `sh scripts/gen-llms-full.sh`
- [ ] Still zero dependencies (`go.mod` has no `require` lines)
