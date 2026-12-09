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
- **Stop hook** `gorus hook`: after 5 file edits or a commit with no memory
  stored, asks Claude once to store one line, or nothing. It reads the
  session transcript on your machine and sends nothing. `GORUS_NUDGE=0`
  turns it off.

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

## What it runs, stores and sends

- **Runs** only the `gorus` binary you installed: `gorus mcp` as the MCP server
  and `gorus hook` on each prompt and at session start. The plugin itself
  contains no code, only these settings.
- **Reads** the prompt text (to search memory) and your memory store.
- **Stores** memories in a folder on your machine: `~/.gorus`, or `GORUS_HOME`
  if you set it. Nothing is uploaded.
- **Sends** nothing by default: the MCP server and the hooks make no network
  requests. The network is used in two cases only, both opt-in:
  `gorus model pull` downloads the optional embedding model from
  huggingface.co when you run it, and if you set `GORUS_EMBED_URL`, memory and
  prompt text goes to that embedding endpoint.

Options such as a per-project namespace (`gorus hook -ns auto`) and the
measured precision of the hook are in the
[guide](https://github.com/chadixearth/gorus/blob/main/GUIDE.md#automatic-recall-with-hooks).
