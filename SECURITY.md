# Security Policy

## Scope & threat model

`gorus` runs locally as a single static binary and stores memories in plain text (`~/.gorus/memories.jsonl`, created with mode `0600` on Unix). By default it makes **zero network calls**; network access happens only when you explicitly run `gorus model pull` (Hugging Face HTTPS download) or configure `GORUS_EMBED_URL` (an OpenAI-compatible embeddings endpoint).

Because the log is plain text, **never store passwords, API keys, private keys, or secrets in memories.**

## Supported versions

Security fixes go into the latest release (currently `0.2.x`); older versions are not patched. Update with the command for your install method in the [guide](GUIDE.md#14-updating).

## Reporting a vulnerability

Please **do not** open a public GitHub issue for security vulnerabilities.

Instead, report vulnerabilities privately through [GitHub Security Advisories](https://github.com/chadixearth/gorus/security/advisories/new). Include:

- Affected version (`gorus version`) and OS/architecture
- Steps to reproduce or a minimal proof of concept
- Potential impact (e.g. path traversal, file corruption, malformed MCP input crash)

You will receive an acknowledgement within 72 hours and a coordinated fix timeline once reproduced.
