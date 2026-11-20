package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"trip-sitter/internal/agent"
	"trip-sitter/internal/config"
	"trip-sitter/internal/evidence"
)

const defaultConfig = `{
  "base_ref": "HEAD",
  "copy_files": [".env"],
  "backend": {
    "dir": "backend",
    "start": "uvicorn app.main:app --port {port}",
    "reset_db": "python seed.py"
  },
  "frontend": {
    "dir": "frontend",
    "components": "src/components"
  }
}
`

var excludeLines = []string{".trip-sitter/", ".trip-sitter-preview/"}

// settingsSnippet va in .claude/settings.json; init non lo scrive da solo.
const settingsSnippet = `{
  "hooks": {
    "Stop": [
      {
        "hooks": [
          { "type": "command", "command": "trip-sitter review --hook", "timeout": 1800 }
        ]
      }
    ],
    "PostToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          { "type": "command", "command": "trip-sitter hook post-tool-use" }
        ]
      }
    ]
  }
}`

const mcpCommand = "claude mcp add trip-sitter -- trip-sitter mcp"

func main() {
	cmd := ""
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "init":
		if err := runInit(".", os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "errore:", err)
			os.Exit(1)
		}
	case "mcp":
		if err := runMCP(); err != nil {
			fmt.Fprintln(os.Stderr, "errore:", err)
			os.Exit(1)
		}
	case "review":
		fmt.Fprintf(os.Stderr, "%s: non implementato\n", cmd)
		os.Exit(1)
	case "hook":
		if len(os.Args) != 3 || os.Args[2] != "post-tool-use" {
			fmt.Fprintln(os.Stderr, "uso: trip-sitter hook post-tool-use")
			os.Exit(2)
		}
		os.Exit(runHookPostToolUse(".", os.Stdin, os.Stderr))
	default:
		fmt.Fprintln(os.Stderr, "uso: trip-sitter init | review [--hook] | mcp | hook post-tool-use")
		os.Exit(2)
	}
}

// runHookPostToolUse registra il comando Bash dell'agente. Ritorna sempre 0: gli errori vanno solo su stderr.
// Con TRIP_SITTER_REVIEWER=1 (il revisore AI) non registra nulla.
func runHookPostToolUse(projectDir string, stdin io.Reader, stderr io.Writer) int {
	if os.Getenv("TRIP_SITTER_REVIEWER") == "1" {
		_, _ = io.Copy(io.Discard, stdin)
		return 0
	}
	if err := evidence.Record(filepath.Join(projectDir, ".trip-sitter"), stdin); err != nil {
		fmt.Fprintln(stderr, "trip-sitter hook post-tool-use:", err)
	}
	return 0
}

// runMCP serve il server MCP su stdio, con lo stato della directory corrente.
func runMCP() error {
	dir, err := filepath.Abs(".")
	if err != nil {
		return err
	}
	return agent.NewMCPServer(filepath.Join(dir, ".trip-sitter")).Run(context.Background(), &mcp.StdioTransport{})
}

// runInit crea .trip-sitter.json (se manca) e esclude lo stato del tool da git.
func runInit(dir string, out io.Writer) error {
	exclude, err := exec.Command("git", "-C", dir, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude").Output()
	if err != nil {
		return fmt.Errorf("%s non è un repository git: esegui `git init` prima", dir)
	}
	excludePath := strings.TrimSpace(string(exclude))

	cfgPath := filepath.Join(dir, config.FileName)
	if _, err := os.Stat(cfgPath); os.IsNotExist(err) {
		if err := os.WriteFile(cfgPath, []byte(defaultConfig), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(out, "creato %s\n", cfgPath)
	} else {
		fmt.Fprintf(out, "%s esiste già, non lo modifico\n", cfgPath)
	}

	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		return err
	}
	cur, err := os.ReadFile(excludePath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	have := map[string]bool{}
	for _, l := range strings.Split(string(cur), "\n") {
		have[strings.TrimSpace(l)] = true
	}
	add := ""
	for _, l := range excludeLines {
		if !have[l] {
			add += l + "\n"
		}
	}
	if add != "" {
		if len(cur) > 0 && !strings.HasSuffix(string(cur), "\n") {
			add = "\n" + add
		}
		f, err := os.OpenFile(excludePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		if _, err := f.WriteString(add); err != nil {
			return err
		}
	}

	fmt.Fprintf(out, "\nAggiungi a .claude/settings.json (non lo modifico):\n%s\n", settingsSnippet)
	fmt.Fprintf(out, "\nRegistra il server MCP:\n  %s\n", mcpCommand)
	return nil
}
