---
name: mintlify-mdx-sync
description: Refreshes Label Labs Mintlify MDX from verified app behavior. Use when the user runs $mintlify-mdx-sync or asks to regenerate the docs after a code change.
---

# Refresh Label Labs docs

Update the relevant MDX under `docs/site/` from the current source and leave the edits ready for review.

1. Use the pages, feature, or Git range the user names. With no target, inspect working tree changes and the branch diff from its merge base with `origin/master`. On a clean checkout of `master`, inspect the latest commit against its first parent. Skip changes that leave documented behavior accurate.
2. Map each user-facing change to its existing page using `docs/site/docs.json`. Verify behavior in `src/` and `backend/`. Check `package.json`, `scripts/`, or `.github/workflows/` for command, build, and release changes. Use committed and uncommitted source as evidence. Preserve unrelated edits and existing MDX components.
3. Use the repo-local CLI to read `mint instructions write` from `docs/site/` when it is available. Update the smallest set of pages and preserve their URLs. For inference copy, distinguish CPU ONNX inference without Python setup, optional `.pt` conversion on supported platforms, and DirectML acceleration on compatible Windows hardware.
4. Run `rtk git diff --check` and `bun run docs:validate` if the script exists. Otherwise run `mint validate` from `docs/site/` with the installed CLI or the repo-local binary. Report any check you cannot run and any findings outside the edit scope.
5. Summarize the changed pages and checks. Stop with local MDX edits. Commit, open a PR, or publish only when the user asks.

Examples:

- `$mintlify-mdx-sync` to refresh pages affected by the current code changes.
- `$mintlify-mdx-sync refresh the homepage from the README and current inference code` to update `docs/site/index.mdx`.
