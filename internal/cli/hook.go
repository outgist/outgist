package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

const snippetShell = `# --- outgist shell aliases (bash / zsh) -----------------------------------------
# Add to ~/.bashrc or ~/.zshrc, or print with: outgist hook install shell
# Wrapped commands still run exactly as before; outgist only compresses what the
# terminal (or coding agent) sees.

og() { outgist run -- "$@"; }

alias pytest='outgist run --label pytest -- pytest'
alias jest='outgist run --label jest -- jest'
alias gotest='outgist run --label gotest -- go test ./...'
alias gd='outgist run --label diff -- git diff'
alias kubectl='outgist run --label kubectl -- kubectl'

# Not sure? Prefix any noisy command once:
#   outgist run -- npm test
# For interactive programs (editors, pagers, REPLs) bypass capture:
#   outgist run --raw -- vim file.go   (or just run them normally)
`

const snippetPowerShell = `# --- outgist shell aliases (PowerShell) -----------------------------------------
# Add to $PROFILE, or print with: outgist hook install powershell

function og { outgist run -- @args }
function pytest { outgist run --label pytest -- pytest @args }
function jest { outgist run --label jest -- jest @args }
function gd { outgist run --label diff -- git diff @args }
`

const snippetClaudeCode = `# --- Claude Code / MCP clients ----------------------------------------------
# Preferred: expose outgist as an MCP server (tools: run, recall, list_runs).
# The tool descriptions tell the model to call recall instead of re-running.

# CLI shortcut:
claude mcp add outgist -- outgist mcp

# Or commit a project-scoped .mcp.json:
{
  "mcpServers": {
    "outgist": {
      "command": "outgist",
      "args": ["mcp"]
    }
  }
}

# If you prefer the CLI wrapper in Bash, wrap noisy commands with:
#   outgist run -- pytest -q
# Client hooks that rewrite tool arguments are not universally available;
# when in doubt use the MCP server above.
`

const snippetCodex = `# --- Codex CLI ---------------------------------------------------------------
# Add to ~/.codex/config.toml (or a project config) to expose outgist as MCP:

[mcp_servers.outgist]
command = "outgist"
args = ["mcp"]

# Then ask the agent to run tests through the outgist tools, or use:
#   outgist run -- pytest -q
`

func (a *app) hookCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hook install <target>",
		Short: "Print integration snippets for shells and MCP clients",
		Long: `Print (never write) ready-to-paste integration snippets.

Targets:
  shell | bash | zsh     shell aliases and a generic "og" wrapper
  powershell             PowerShell function aliases
  claude-code            Claude Code MCP setup (.mcp.json + command)
  codex                  Codex CLI MCP config snippet`,
	}
	install := &cobra.Command{
		Use:   "install <target>",
		Short: "Print the snippet for a target (does not modify any files)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target := strings.ToLower(strings.TrimSpace(args[0]))
			var snippet string
			switch target {
			case "shell", "bash", "zsh":
				snippet = snippetShell
			case "powershell", "pwsh", "ps":
				snippet = snippetPowerShell
			case "claude-code", "claude", "claude_code":
				snippet = snippetClaudeCode
			case "codex":
				snippet = snippetCodex
			default:
				return fmt.Errorf("unknown target %q (valid: shell, bash, zsh, powershell, claude-code, codex)", args[0])
			}
			fmt.Fprint(cmd.OutOrStdout(), snippet)
			return nil
		},
	}
	cmd.AddCommand(install)
	return cmd
}
