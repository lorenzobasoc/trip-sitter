// Package workspace prepara il worktree base e individua i file cambiati in head.
package workspace

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"trip-sitter/internal/config"
)

type Area struct{ BE, FE bool }

// Git esegue git in dir e restituisce stdout; l'errore include stderr.
func Git(dir string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		msg := err.Error()
		if ee, ok := err.(*exec.ExitError); ok {
			msg += ": " + strings.TrimSpace(string(ee.Stderr))
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return string(out), nil
}

// PrepareBase (ri)crea il worktree della base in <project>/.trip-sitter/worktrees/base.
func PrepareBase(projectDir string, cfg config.Config) (string, error) {
	projectDir, err := filepath.Abs(projectDir)
	if err != nil {
		return "", err
	}
	base := filepath.Join(projectDir, ".trip-sitter", "worktrees", "base")
	if _, err := os.Stat(base); err == nil {
		if _, err := Git(projectDir, "worktree", "remove", "--force", base); err != nil {
			return "", fmt.Errorf("impossibile rimuovere il worktree base: %w", err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		return "", err
	}
	_, _ = Git(projectDir, "worktree", "prune")
	if _, err := Git(projectDir, "worktree", "add", "--force", "--detach", base, cfg.BaseRef); err != nil {
		return "", fmt.Errorf("impossibile creare il worktree base su %s: %w", cfg.BaseRef, err)
	}
	for _, f := range cfg.CopyFiles {
		data, err := os.ReadFile(filepath.Join(projectDir, f))
		if os.IsNotExist(err) {
			continue // ponytail: file opzionale assente in head, nessun errore
		}
		if err != nil {
			return "", fmt.Errorf("copia di %s: %w", f, err)
		}
		dst := filepath.Join(base, f)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(dst, data, 0o600); err != nil {
			return "", fmt.Errorf("copia di %s: %w", f, err)
		}
	}
	headNM := filepath.Join(projectDir, cfg.Frontend.Dir, "node_modules")
	if _, err := os.Stat(headNM); err == nil {
		baseNM := filepath.Join(base, cfg.Frontend.Dir, "node_modules")
		if err := os.MkdirAll(filepath.Dir(baseNM), 0o755); err != nil {
			return "", err
		}
		_ = os.Remove(baseNM)
		if err := os.Symlink(headNM, baseNM); err != nil {
			return "", fmt.Errorf("symlink node_modules: %w", err)
		}
	}
	return base, nil
}

// ChangedFiles elenca i file tracciati modificati rispetto a baseRef più i non tracciati.
func ChangedFiles(projectDir, baseRef string) ([]string, error) {
	tracked, err := Git(projectDir, "diff", "--name-only", "-z", baseRef)
	if err != nil {
		return nil, err
	}
	untracked, err := Git(projectDir, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Split(tracked+untracked, "\x00") {
		if f != "" && !IsToolState(f) {
			files = append(files, f)
		}
	}
	slices.Sort(files)
	return slices.Compact(files), nil
}

// IsToolState dice se il percorso è stato del tool (.trip-sitter*).
func IsToolState(path string) bool {
	for _, seg := range strings.Split(path, "/") {
		if strings.HasPrefix(seg, ".trip-sitter") {
			return true
		}
	}
	return false
}

func Classify(files []string, cfg config.Config) Area {
	var a Area
	for _, f := range files {
		a.BE = a.BE || strings.HasPrefix(f, cfg.Backend.Dir+"/")
		a.FE = a.FE || strings.HasPrefix(f, cfg.Frontend.Dir+"/")
	}
	return a
}

// Components restituisce i nomi (senza estensione) dei .tsx sotto <Dir>/<Components>.
func Components(changed []string, cfg config.Frontend) []string {
	prefix := cfg.Dir + "/" + cfg.Components + "/"
	var names []string
	for _, f := range changed {
		if strings.HasPrefix(f, prefix) && strings.HasSuffix(f, ".tsx") {
			names = append(names, strings.TrimSuffix(filepath.Base(f), ".tsx"))
		}
	}
	return names
}
