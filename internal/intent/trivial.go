package intent

import (
	"path/filepath"
	"regexp"
	"strings"
)

var (
	tsImport = regexp.MustCompile(`^import\s+(?:.+\s+from\s+)?['"][^'"]+['"];?$`)
	tsOpen   = regexp.MustCompile(`^import\s+(?:type\s+)?\{$`)
	tsClose  = regexp.MustCompile(`^\}\s*from\s+['"][^'"]+['"];?$`)
	tsMember = regexp.MustCompile(`^[\w$]+(?:\s+as\s+[\w$]+)?,?$`)
	pyMember = regexp.MustCompile(`^[\w, ]*\)?,?$`)
	tsExts   = map[string]bool{".ts": true, ".tsx": true, ".js": true, ".jsx": true}
)

// IsImportOnly dice se ogni riga non vuota di h (+ e -) è un import: un hunk così non richiede una review.
// Solo Python e TypeScript/JavaScript; un hunk misto o un'estensione sconosciuta non è mai banale.
// ponytail: le righe si leggono come testo, non con tree-sitter, perché un frammento di hunk non è un file intero.
func IsImportOnly(h Hunk) bool {
	ext := filepath.Ext(h.File)
	if ext != ".py" && !tsExts[ext] {
		return false
	}
	seen := false
	inBlock := false // dentro "from x import (" o "import {"
	for _, line := range strings.Split(h.Text, "\n") {
		t := strings.TrimSpace(strings.TrimLeft(line, "+-"))
		if t == "" {
			continue
		}
		seen = true
		t = stripTail(t, ext)
		if strings.Contains(t, ";") { // più istruzioni sulla stessa riga: non è solo un import
			return false
		}
		var ok bool
		if ext == ".py" {
			ok, inBlock = pyLine(t, inBlock)
		} else {
			ok, inBlock = tsLine(t, inBlock)
		}
		if !ok {
			return false
		}
	}
	return seen && !inBlock
}

// stripTail toglie il commento finale e un ";" finale. Un "#" o un "//" dentro una stringa fa tagliare
// troppo: la riga diventa "non banale", che è il lato sicuro.
func stripTail(t, ext string) string {
	marker := "//"
	if ext == ".py" {
		marker = "#"
	}
	if i := strings.Index(t, marker); i >= 0 {
		t = t[:i]
	}
	return strings.TrimSuffix(strings.TrimSpace(t), ";")
}

func pyLine(t string, inBlock bool) (ok, open bool) {
	if inBlock {
		return pyMember.MatchString(t), !strings.Contains(t, ")")
	}
	switch {
	case strings.HasPrefix(t, "import "):
		return true, false
	case strings.HasPrefix(t, "from ") && strings.Contains(t, " import "):
		return true, strings.HasSuffix(t, "(") || (strings.Contains(t, "(") && !strings.Contains(t, ")"))
	}
	return false, false
}

func tsLine(t string, inBlock bool) (ok, open bool) {
	if inBlock {
		if tsClose.MatchString(t) {
			return true, false
		}
		return tsMember.MatchString(t), true
	}
	switch {
	case tsOpen.MatchString(t):
		return true, true
	case tsImport.MatchString(t):
		return true, false
	}
	return false, false
}
