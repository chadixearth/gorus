#!/bin/sh
# Writes docs/llms-full.txt: the README and the guide in one Markdown file for
# LLMs (https://llmstxt.org). CI fails when the committed copy is stale, so run
# `sh scripts/gen-llms-full.sh` after editing README.md or GUIDE.md.
set -eu
cd "$(dirname "$0")/.."
blob=https://github.com/chadixearth/gorus/blob/main
{
  printf '# gorus: complete documentation\n\n'
  printf '> Fast local long-term memory for AI agents. This file joins the README and the complete guide for LLMs. The short index is https://chadixearth.github.io/gorus/llms.txt and the source is https://github.com/chadixearth/gorus.\n'
  for f in README.md GUIDE.md; do
    printf '\n---\n\nSource: %s/%s\n\n' "$blob" "$f"
    tr -d '\r' < "$f" | sed -E \
      -e '/^(\[!\[|!\[|<img )/d' \
      -e "s#\]\((README|GUIDE|CHANGELOG|CONTRIBUTING|CODE_OF_CONDUCT|SECURITY)\.md#](${blob}/\1.md#g" \
      -e "s#\]\((LICENSE|CITATION\.cff|go\.mod)\)#](${blob}/\1)#g"
  done
} > docs/llms-full.txt
