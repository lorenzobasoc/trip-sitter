// Package workspace prepara il worktree base e individua i file cambiati in head.
package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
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
	// --no-renames: un componente rinominato con git mv è cancellato sotto il vecchio nome (vedi AffectedComponents).
	tracked, err := Git(projectDir, "diff", "--name-only", "--no-renames", "-z", baseRef)
	if err != nil {
		return nil, err
	}
	untracked, err := Git(projectDir, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	return cleanFiles(tracked + untracked), nil
}

// AddedFiles elenca i file presenti in head e assenti alla base: tracciati aggiunti più i non tracciati.
func AddedFiles(projectDir, baseRef string) ([]string, error) {
	// --no-renames: un file rinominato è un aggiunto (il nome nuovo), non una rinomina che il filtro perderebbe.
	added, err := Git(projectDir, "diff", "--name-only", "--no-renames", "--diff-filter=A", "-z", baseRef)
	if err != nil {
		return nil, err
	}
	untracked, err := Git(projectDir, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	return cleanFiles(added + untracked), nil
}

// cleanFiles divide una lista separata da NUL, toglie i file del tool, ordina e rimuove i doppi.
func cleanFiles(nul string) []string {
	var files []string
	for _, f := range strings.Split(nul, "\x00") {
		if f != "" && !IsToolState(f) {
			files = append(files, f)
		}
	}
	slices.Sort(files)
	return slices.Compact(files)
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

// Affected è un componente toccato dal giro: modificato, nuovo (solo in head) o che importa un .ts/.tsx modificato (Via).
type Affected struct {
	Name, File, Via string
	New, Removed    bool // Removed: il componente esiste in base ma non in head
}

// importRe cattura i percorsi relativi di import, export from, import() e import 'x'.
var importRe = regexp.MustCompile(`(?:from|import)\s*\(?\s*['"](\.{1,2}/[^'"]+)['"]`)

// AffectedComponents restituisce i componenti sotto <Dir>/<Components> che il giro tocca: quelli modificati o nuovi,
// e quelli che importano (anche a più livelli) un .ts o .tsx modificato. Si legge head da projectDir.
func AffectedComponents(projectDir string, changed, added []string, cfg config.Frontend) ([]Affected, error) {
	changedTS := map[string]bool{}
	for _, f := range changed {
		if isTS(f) {
			changedTS[f] = true
		}
	}
	compRoot := path.Join(cfg.Dir, cfg.Components)
	var files []string
	root := filepath.Join(projectDir, filepath.FromSlash(compRoot))
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root {
				return fs.SkipDir // la preview importa ../src/components/<Nome>: le sottocartelle non si nominano così
			}
			return nil
		}
		// Cart.test.tsx, Cart.stories.tsx: un file con un punto nel nome non è un componente.
		if name := d.Name(); strings.HasSuffix(name, ".tsx") && strings.Count(name, ".") == 1 {
			rel, _ := filepath.Rel(projectDir, p)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	// Un componente cancellato in head non è più su disco: il giro lo tocca lo stesso, segnato Removed.
	removed := map[string]bool{}
	for _, f := range changed {
		if path.Dir(f) == compRoot && strings.HasSuffix(f, ".tsx") && strings.Count(path.Base(f), ".") == 1 && !slices.Contains(files, f) {
			files = append(files, f)
			removed[f] = true
		}
	}
	slices.Sort(files)
	var out []Affected
	for _, f := range files {
		a := Affected{Name: strings.TrimSuffix(path.Base(f), ".tsx"), File: f, New: slices.Contains(added, f), Removed: removed[f]}
		switch {
		case a.New, slices.Contains(changed, f):
		default:
			a.Via = reachesChanged(projectDir, f, changedTS, map[string]bool{})
			if a.Via == "" {
				continue
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// reachesChanged cerca in profondità, sugli import relativi di file, il primo .ts/.tsx modificato raggiungibile: "" se nessuno.
func reachesChanged(projectDir, file string, changedTS, seen map[string]bool) string {
	if seen[file] {
		return ""
	}
	seen[file] = true
	data, err := os.ReadFile(filepath.Join(projectDir, filepath.FromSlash(file)))
	if err != nil {
		return ""
	}
	for _, m := range importRe.FindAllStringSubmatch(string(data), -1) {
		target := resolveImport(projectDir, path.Dir(file), m[1])
		if target == "" {
			continue
		}
		if changedTS[target] {
			return target
		}
		if via := reachesChanged(projectDir, target, changedTS, seen); via != "" {
			return via
		}
	}
	return ""
}

// resolveImport trova il file di un import relativo tra .ts e .tsx; "" se non esiste.
func resolveImport(projectDir, dir, spec string) string {
	base := path.Join(dir, spec)
	for _, cand := range []string{base, base + ".ts", base + ".tsx"} {
		if !isTS(cand) {
			continue
		}
		if info, err := os.Stat(filepath.Join(projectDir, filepath.FromSlash(cand))); err == nil && info.Mode().IsRegular() {
			return cand
		}
	}
	return ""
}

func isTS(f string) bool { return strings.HasSuffix(f, ".ts") || strings.HasSuffix(f, ".tsx") }
