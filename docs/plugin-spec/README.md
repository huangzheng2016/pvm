# PVM App Plugin Specification Index

This directory maintains the versioned specifications for PVM in-VM application installation plugins (`.pvmapp` archives and signed remote indexes).

## Schema Versions

| Schema Version | Status | Specification | Summary |
|---|---|---|---|
| `1` | Current | [v1.md](v1.md) / [v1.zh-CN.md](v1.zh-CN.md) | Initial `.pvmapp` archive format, `manifest.json` (`"schema": 1`), OpenSSH `SSHSIG` (`ecdsa-sha2-nistp384` default), host store, per-VM receipts, and two-layer upgrade model |

## Versioning Policy

- Every `manifest.json` and `index.json` declares an integer `"schema"` field that binds it to the matching `v<N>.md` document in this directory.
- Backwards-compatible additions (optional fields with safe defaults) are documented in place without breaking existing v1 parsers.
- Breaking changes to archive layout, required manifest fields, signature namespaces, or script execution contracts increment `"schema"` and add a new `v<N>.md` + `v<N>.zh-CN.md` while keeping all historical versions intact.

## Repository and Package Naming Convention

Plugin repositories should follow the naming pattern **`pvm-app-<original-app-name>`**, where `<original-app-name>` matches the upstream product's canonical lowercase name (`[a-z0-9][a-z0-9-]{0,31}`).

CLI tools and desktop GUI applications are packaged as separate plugins and repositories rather than bundled together:

- `pvm-app-claude-code` (Anthropic Claude Code CLI, `id: "claude-code"`) vs `pvm-app-claude-desktop` (Anthropic Claude Desktop GUI, `id: "claude-desktop"`)
- `pvm-app-codex` (OpenAI Codex CLI, `id: "codex"`) vs `pvm-app-chatgpt` (future OpenAI ChatGPT Desktop GUI, `id: "chatgpt"`)
