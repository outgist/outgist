package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

const snippetShell = `# --- sqz shell aliases (bash / zsh) -----------------------------------------
# Add to ~/.bashrc or ~/.zshrc, or print with: sqz hook install shell
# Wrapped commands still run exactly as before; sqz only compresses what the
# terminal (or coding agent) sees.

sq() { sqz run -- "$@"; }

alias pytest='sqz run --label pytest -- pytest'
alias jest='sqz run --label jest -- jest'
alias gotest='sqz run --label gotest -- go test ./...'
alias gd='sqz run --label diff -- git diff'
alias kubectl='sqz run --label kubectl -- kubectl'

# Not sure? Prefix any noisy command once:
#   sqz run -- npm test
# For interactive programs (editors, pagers, REPLs) bypass capture:
#   sqz run --raw -- vim file.go   (or just run them normally)
`

const snippetPowerShell = `# --- sqz shell aliases (PowerShell) -----------------------------------------
# Add to $PROFILE, or print with: sqz hook install powershell

function sq { sqz run -- @args }
function pytest { sqz run --label pytest -- pytest @args }
function jest { sqz run --label jest -- jest @args }
function gd { sqz run --label diff -- git diff @args }
`

const snippetClaudeCode = `# --- Claude Code / MCP clients ----------------------------------------------
# Preferred: expose sqz as an MCP server (tools: run, recall, list_runs).
# The tool descriptions tell the model to call recall instead of re-running.

# CLI shortcut:
claude mcp add sqz -- sqz mcp

# Or commit a project-scoped .mcp.json:
{
  "mcpServers": {
    "sqz": {
      "command": "sqz",
      "args": ["mcp"]
    }
  }
}

# If you prefer the CLI wrapper in Bash, wrap noisy commands with:
#   sqz run -- pytest -q
# Client hooks that rewrite tool arguments are not universally available;
# when in doubt use the MCP server above.
`

const snippetCodex = `# --- Codex CLI ---------------------------------------------------------------
# Add to ~/.codex/config.toml (or a project config) to expose sqz as MCP:

[mcp_servers.sqz]
command = "sqz"
args = ["mcp"]

# Then ask the agent to run tests through the sqz tools, or use:
#   sqz run -- pytest -q
`

func (a *app) hookCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hook install <target>",
		Short: "Print integration snippets for shells and MCP clients",
		Long: `Print (never write) ready-to-paste integration snippets.

Targets:
  shell | bash | zsh     shell aliases and a generic "sq" wrapper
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
