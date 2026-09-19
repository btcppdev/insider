# Codex browser setup

The repository pins `@playwright/mcp` in `package-lock.json` and supplies Node/npm through `flake.nix`. The MCP server should always be launched through the flake so it does not depend on a host Node installation.

Install the pinned npm dependencies once:

```sh
nix develop -c just setup
```

The persistent Codex registration is:

```toml
mcp_optional_startup_grace_ms = 10000

[mcp_servers.playwright]
command = "/nix/var/nix/profiles/default/bin/nix"
args = ["develop", "/Users/niftynei/dev/btcpp-insider", "--command", "./node_modules/.bin/playwright-mcp", "--browser=chrome", "--isolated", "--output-dir=target/playwright-mcp"]
cwd = "/Users/niftynei/dev/btcpp-insider"
startup_timeout_sec = 60
tool_timeout_sec = 120
enabled = true
```

The longer optional-server grace is important here because entering a Nix shell can take more than Codex's default one-second MCP catalog window, especially after a flake change.

This entry belongs in `~/.codex/config.toml` when the browser should be available in every local Codex project. Codex CLI, the IDE extension, and the desktop app share that configuration on the same host. Restart Codex after adding or changing an MCP server.

To run the same server manually for troubleshooting:

```sh
nix develop -c just mcp-playwright
```

The MCP launches an isolated Chrome profile and writes screenshots, traces, and other generated artifacts below `target/playwright-mcp/`. Chrome itself is the native macOS application; the Node runtime, npm package, and MCP process come from the Nix development shell.
