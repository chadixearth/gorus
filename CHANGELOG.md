# Changelog

All notable changes to gorus. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/)
and versions follow [Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added

- **Temporal history.** `memory_store` takes `supersedes` (`gorus add -supersedes id,id`): when a fact
  changes ("we moved from AWS to GCP"), the old memory stays in the log, marked outdated with the id of its
  replacement and the time, instead of being overwritten or left to contradict the new one. Search, the
  hook and `list` skip outdated memories; `memory_search` with `history: true` (`gorus search -history`)
  returns them, marked. `memory_store` names up to two existing memories on the same subject (most of the
  new memory's rare words) so the agent can supersede them; on the eval corpus that happens for 18 of 240
  memories. `gorus stats` counts outdated memories. The index snapshot format changes, so the first start
  rebuilds it from the log.
- **The Stop hook asks for a memory after real work.** When a turn brings the work since the last
  `memory_store` to 5 file edits, or runs `git commit`, `gorus hook` asks the agent once to store one dense
  line, or nothing if nothing is worth keeping. A turn that starts past the threshold is not asked again.
  `-nudge N` changes the threshold and `-nudge 0` or `GORUS_NUDGE=0` turns it off. The plugin installs it.

### Fixed

- **The Windows installer updates a running gorus.** `install.ps1` stopped with "Could not replace
  gorus.exe" while an agent was running `gorus mcp`, which is when most people update. It now renames the
  running binary to `gorus.exe.old-<id>`, installs the new one, and deletes the old copy once nothing runs
  it (at the latest on the next install).
- **Long memories keep the part that matches.** When a memory is longer than the space it gets (400
  characters per memory in the hook), gorus keeps the sentences with the most query words. It now also
  splits at semicolons, so a dense one-line memory shows the clause that matches instead of only its start.

### Changed

- The installers' next steps point to the Claude Code plugin.
- The plugin README lists what the plugin runs, stores and sends.

## [0.2.0] - 2026-12-08

### Added

- **Automatic recall: `gorus hook`.** A Claude Code hook that adds matching memories to every prompt, so
  the agent does not have to remember to search. On `UserPromptSubmit` it searches memory with the prompt
  and adds the memories that clear a relevance floor (at most 3, about 300 tokens); an unrelated prompt
  ("yes", "run the tests") gets nothing and costs nothing. On `SessionStart` it adds a one-line note on the
  store. It never blocks a prompt: any problem goes to stderr and the exit status stays 0. Plain text on
  stdin works too (`-format text`), for other agents and scripts.
- `gorus eval` now ends with an auto-recall table for every embedder. Wrapped in three prompt styles, the
  140 answerable queries of the bundled set got a relevant memory 66% of the time, 74-94% of the added
  memories were relevant, and unrelated prompts got nothing in 298 of 300 runs. A call takes 66-80 ms with
  10,000 memories, process start included.
- `Hit.Match` (in `gorus search -json` too): the query words a memory contains, weighted by rarity, an
  absolute relevance signal that stays meaningful for long queries such as a whole prompt.
- `-ns auto` for `gorus mcp` and `gorus hook` (and `GORUS_NS=auto`): the namespace is the name of the git
  repository of the project (`CLAUDE_PROJECT_DIR` when Claude Code sets it, else the working directory),
  read from the `origin` remote so every clone and worktree of a repository shares one namespace.
- **Claude Code plugin:** `/plugin marketplace add chadixearth/gorus` then `/plugin install gorus@gorus`
  registers the MCP server and both hooks.
- **Gemini CLI extension:** `gemini extensions install https://github.com/chadixearth/gorus`. Releases
  carry per-platform extension archives that include the binary.
- **Claude Desktop bundle:** every release has `gorus.mcpb` (one macOS binary for Intel and Apple Silicon,
  plus Windows) for a one-click install.
- **Official MCP Registry:** every release publishes `io.github.chadixearth/gorus`.
- `CHANGELOG.md`, `CODE_OF_CONDUCT.md`, a pull request template and Dependabot updates for GitHub Actions.

### Fixed

- The README listed OpenCode with the `mcpServers` config of Cursor and Claude Desktop; OpenCode uses its
  own `mcp` key.

## [0.1.2] - 2026-12-08

### Added

- One-line installers with SHA-256 verification (`install.sh`, `install.ps1`), a Homebrew tap
  (`brew install chadixearth/tap/gorus`), a Docker image (`ghcr.io/chadixearth/gorus`), and manifests for
  Glama and the MCP Registry.
- Go 1.22 support, the gorus logo, and landing pages for Claude Code memory, the Mem0 comparison and the
  architecture.

## [0.1.1] - 2026-12-08

### Fixed

- Data-safety bugs in the store, importer and MCP server: a log compacted by another process could be
  missed on Windows; a torn last line swallowed the next write; export then import lost ids, dates and
  importance; `add -id` with an unknown id created a memory; the MCP server panicked on `expand=-1`
  with no hits.
- Plural acronyms ("JWTs") stay one word in the tokenizer.
- Eval numbers and the reembed, import and backup docs.

### Added

- CI checks gofmt and runs the race detector; the release version comes from the tag.

## [0.1.0] - 2026-12-07

First public release: one static Go binary with zero dependencies that works as an MCP server and a CLI,
hybrid BM25 + quantized vector + entity-graph search, token-budgeted output, dedup on write, a pure-Go
Model2Vec embedder, and import of Claude Code memory files.

[Unreleased]: https://github.com/chadixearth/gorus/compare/v0.2.0...HEAD
[0.2.0]: https://github.com/chadixearth/gorus/compare/v0.1.2...v0.2.0
[0.1.2]: https://github.com/chadixearth/gorus/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/chadixearth/gorus/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/chadixearth/gorus/releases/tag/v0.1.0
