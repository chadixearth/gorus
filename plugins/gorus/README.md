# gorus plugin for Claude Code

Long-term memory for Claude Code in one step: this plugin registers the
[gorus](https://github.com/chadixearth/gorus) MCP server and two hooks.

- **MCP server** `gorus mcp`: the tools `memory_search`, `memory_store`,
  `memory_forget`, `memory_related`, `memory_get` and `memory_stats`.
- **UserPromptSubmit hook** `gorus hook`: searches memory with each prompt and
  adds the memories that clear a relevance floor (at most 3, about 300 tokens).
  An unrelated prompt ("yes", "run the tests") gets nothing and costs nothing.
- **SessionStart hook** `gorus hook`: a one-line note on how many memories
  are stored, so Claude knows the memory is there.

## Install

1. Install the `gorus` binary, version 0.2.0 or later (`gorus version` shows yours), so it is on your PATH:

   ```bash
   brew install chadixearth/tap/gorus                                          # macOS / Linux
   curl -fsSL https://raw.githubusercontent.com/chadixearth/gorus/main/install.sh | sh
   ```

   ```powershell
   irm https://raw.githubusercontent.com/chadixearth/gorus/main/install.ps1 | iex   # Windows
   ```

2. In Claude Code:

   ```text
   /plugin marketplace add chadixearth/gorus
   /plugin install gorus@gorus
   ```

If you registered gorus before with `claude mcp add gorus ...`, remove that
entry (`claude mcp remove gorus`) so the server does not run twice.

Options such as a per-project namespace (`gorus hook -ns auto`) and the
measured precision of the hook are in the
[guide](https://github.com/chadixearth/gorus/blob/main/GUIDE.md#automatic-recall-with-hooks).
