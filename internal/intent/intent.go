// Package intent gestisce gli intenti dichiarati, gli hunk del diff in head e la loro assegnazione.
package intent

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"trip-sitter/internal/workspace"
)

type Intent struct {
	ID        string   `json:"intent_id"`
	Title     string   `json:"title"`
	Rationale string   `json:"rationale"`
	Symbols   []string `json:"symbols"` // "path/file.py" (file intero) oppure "path/file.py::nome"
}

type Hunk struct {
	File  string `json:"file"`
	Start int    `json:"start"` // righe di head, End incluso; solo cancellazione → Start==End==riga successiva
	End   int    `json:"end"`
	Text  string `json:"text"` // righe +/- dell'hunk
}

func intentsPath(stateDir string) string { return filepath.Join(stateDir, "intents.json") }

// Declare inserisce o sostituisce (per ID) un intento in <stateDir>/intents.json.
func Declare(stateDir string, in Intent) error {
	if in.ID == "" {
		return errors.New("intento senza intent_id")
	}
	all, err := Load(stateDir)
	if err != nil {
		return err
	}
	if i := slices.IndexFunc(all, func(x Intent) bool { return x.ID == in.ID }); i >= 0 {
		all[i] = in
	} else {
		all = append(all, in)
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(intentsPath(stateDir), data, 0o644)
}

// Load legge gli intenti; senza file restituisce nil, nil.
func Load(stateDir string) ([]Intent, error) {
	data, err := os.ReadFile(intentsPath(stateDir))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var all []Intent
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, fmt.Errorf("intents.json: %w", err)
	}
	return all, nil
}

// ChangedHunks elenca gli hunk di head rispetto a baseRef; i file non tracciati sono un hunk intero.
func ChangedHunks(projectDir, baseRef string) ([]Hunk, error) {
	out, err := workspace.Git(projectDir, "-c", "core.quotepath=off", "diff", "-U0", "--no-renames", "--no-color", "--no-ext-diff", baseRef)
	if err != nil {
		return nil, err
	}
	hunks := parseDiff(out)
	untracked, err := workspace.Git(projectDir, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	for _, f := range strings.Split(untracked, "\x00") {
		if f == "" || workspace.IsToolState(f) {
			continue
		}
		// Lstat: un symlink (a cartella o a file, anche rotto) non è codice di questa repo; git lo
		// tiene come testo del link, e seguirlo leggerebbe l'hunk da fuori. Lo stesso per le cartelle.
		p := filepath.Join(projectDir, f)
		info, err := os.Lstat(p)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		hunks = append(hunks, wholeFile(f, data))
	}
	return hunks, nil
}

// Assign divide gli hunk tra gli intenti (che li rivendicano per simbolo o file intero) e le
// modifiche non dichiarate. I simboli si risolvono nella sorgente di head sotto projectDir.
func Assign(projectDir string, hunks []Hunk, intents []Intent) (map[string][]Hunk, []Hunk, error) {
	byIntent := map[string][]Hunk{}
	claimed := make([]bool, len(hunks))
	for _, in := range intents {
		seen := map[int]bool{}
		for _, sym := range in.Symbols {
			file, name, hasName := strings.Cut(sym, "::")
			var ranges [][2]int
			if hasName {
				src, err := os.ReadFile(filepath.Join(projectDir, file))
				if os.IsNotExist(err) {
					continue // file rimosso in head: il simbolo non esiste più
				}
				if err != nil {
					return nil, nil, err
				}
				ranges = SymbolRanges(file, src, name)
				if len(ranges) == 0 {
					continue
				}
			}
			for i, h := range hunks {
				if h.File != file || seen[i] {
					continue
				}
				if hasName && !overlaps(h, ranges) {
					continue
				}
				seen[i] = true
				claimed[i] = true
				byIntent[in.ID] = append(byIntent[in.ID], h)
			}
		}
	}
	var undeclared []Hunk
	for i, h := range hunks {
		if !claimed[i] {
			undeclared = append(undeclared, h)
		}
	}
	return byIntent, undeclared, nil
}

// parseDiff legge l'output di `git diff -U0`. Le righe di intestazione (---/+++) sono
// riconosciute solo fuori da un hunk, perché una riga aggiunta può iniziare con "++".
func parseDiff(out string) []Hunk {
	var hunks []Hunk
	var file string
	var h *Hunk
	var body []string
	inHunk := false
	closeHunk := func() {
		if h != nil && !workspace.IsToolState(h.File) {
			h.Text = strings.Join(body, "\n")
			hunks = append(hunks, *h)
		}
		h, body = nil, nil
	}
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			closeHunk()
			inHunk, file = false, ""
		case strings.HasPrefix(line, "@@"):
			closeHunk()
			inHunk = true
			start, count, ok := hunkRange(line)
			if !ok {
				continue
			}
			h = &Hunk{File: file, Start: start, End: start + count - 1}
			if count == 0 { // solo cancellazione: la riga è quella dopo la cancellazione
				h.Start, h.End = start+1, start+1
			}
		case inHunk:
			// "\ No newline at end of file" non è una riga di codice: non entra nell'hunk.
			if h != nil && line != "" && !strings.HasPrefix(line, `\`) {
				body = append(body, line)
			}
		case strings.HasPrefix(line, "--- "):
			if p := trimPath(strings.TrimPrefix(line, "--- "), "a/"); p != "" {
				file = p
			}
		case strings.HasPrefix(line, "+++ "):
			if p := trimPath(strings.TrimPrefix(line, "+++ "), "b/"); p != "" {
				file = p
			}
		}
	}
	closeHunk()
	return hunks
}

// hunkRange legge "+start[,count]" da un'intestazione "@@ -a,b +start,count @@"; count omesso vale 1.
func hunkRange(line string) (start, count int, ok bool) {
	f := strings.Fields(line)
	if len(f) < 3 || !strings.HasPrefix(f[2], "+") {
		return 0, 0, false
	}
	s, c, hasCount := strings.Cut(f[2][1:], ",")
	start, err := strconv.Atoi(s)
	if err != nil {
		return 0, 0, false
	}
	count = 1
	if hasCount {
		if count, err = strconv.Atoi(c); err != nil {
			return 0, 0, false
		}
	}
	return start, count, true
}

// trimPath toglie il prefisso a/ o b/ e la tabulazione finale che git aggiunge ai nomi con spazi;
// "/dev/null" (file aggiunto o cancellato) dà "".
func trimPath(p, prefix string) string {
	p = strings.TrimSuffix(p, "\t")
	if p == "/dev/null" {
		return ""
	}
	return strings.TrimPrefix(p, prefix)
}

func wholeFile(file string, data []byte) Hunk {
	text := string(data)
	n := strings.Count(text, "\n")
	if text != "" && !strings.HasSuffix(text, "\n") {
		n++
	}
	if n == 0 {
		n = 1
	}
	// Ogni riga di un file non tracciato è aggiunta: come nel diff, ha il prefisso "+".
	body := ""
	if text != "" {
		body = "+" + strings.ReplaceAll(strings.TrimSuffix(text, "\n"), "\n", "\n+")
	}
	return Hunk{File: file, Start: 1, End: n, Text: body}
}
