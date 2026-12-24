<p align="center">
  <a href="https://hostwolf.net"><img src="https://raw.githubusercontent.com/HostWolf/hostwolf-cli/main/.github/logo.png" alt="Hostwolf" width="120"></a>
</p>

<p align="center"><strong>The Hostwolf command-line tool: deploy apps, follow logs and manage databases, volumes and servers from your terminal.</strong></p>

<p align="center">
  <a href="https://www.npmjs.com/package/@hostwolf/cli"><img src="https://img.shields.io/npm/v/@hostwolf/cli.svg" alt="npm"></a>
  <a href="https://pypi.org/project/hostwolf-cli/"><img src="https://img.shields.io/pypi/v/hostwolf-cli.svg" alt="PyPI"></a>
  <a href="https://github.com/HostWolf/hostwolf-cli/releases/latest"><img src="https://img.shields.io/github/v/release/HostWolf/hostwolf-cli" alt="Release"></a>
  <a href="https://github.com/HostWolf/hostwolf-cli/blob/main/LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="MIT"></a>
</p>

`hostwolf` is one small program for [Hostwolf](https://hostwolf.net) that talks to the same REST API as the [SDK](https://github.com/HostWolf/hostwolf-js). Anything it does you can also script yourself.

## Install

| Method | Command |
|---|---|
| npm | `npm i -g @hostwolf/cli` or `npx @hostwolf/cli` ([npm](https://www.npmjs.com/package/@hostwolf/cli)) |
| pip | `pipx install hostwolf-cli` or `pip install hostwolf-cli` ([PyPI](https://pypi.org/project/hostwolf-cli/)) |
| Script (macOS, Linux) | `curl -fsSL https://hostwolf.net/dl/cli/install.sh \| sh` |
| Script (Windows) | `irm https://hostwolf.net/dl/cli/install.ps1 \| iex` |
| GitHub Releases | prebuilt binaries for Linux, macOS and Windows ([latest](https://github.com/HostWolf/hostwolf-cli/releases/latest)) |
| Go | `go install github.com/HostWolf/hostwolf-cli@latest` (installs the program as `hostwolf-cli`) |

The npm and PyPI packages contain the same binaries as the GitHub release and have no install scripts; `packaging/` shows how they are built.

## Quick start

```sh
hostwolf version
hostwolf login                      # paste an API token from https://console.hostwolf.net/security/api-tokens
hostwolf apps list
hostwolf apps deploy my-app --follow
hostwolf apps logs my-app --follow
hostwolf --help
```

In CI skip `login` and set `HOSTWOLF_APPS_TOKEN` instead.

## Links

- [CLI documentation](https://app.hostwolf.net/developers/cli)
- [TypeScript SDK](https://github.com/HostWolf/hostwolf-js) (`npm i @hostwolf/sdk`) and [MCP server](https://github.com/HostWolf/hostwolf-mcp) (`npx -y @hostwolf/mcp`)
- [REST API reference](https://app.hostwolf.net/developers/api)
- [Release notes](https://app.hostwolf.net/developers/changelog)

MIT licence. Copyright (c) 2026 Kewlify LLC.
