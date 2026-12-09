# gorus long-term memory

The gorus MCP server keeps memories that last across sessions and projects.

- Before non-trivial work, call `memory_search` with 2-5 keywords (names, identifiers, error codes) and use what it returns.
- After finishing, call `memory_store` with one dense line that keeps the why; set `kind` (decision, lesson, pattern, fact or event) and a few `tags`.
- Near-duplicates are merged automatically. `memory_related` follows links from a memory id; `memory_forget` drops a stale memory. When a fact changed, store the new one with `supersedes` set to the old id: the old memory is kept as history and search skips it.
