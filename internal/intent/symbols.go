package intent

import (
	"path/filepath"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
	tspython "github.com/tree-sitter/tree-sitter-python/bindings/go"
	tsts "github.com/tree-sitter/tree-sitter-typescript/bindings/go"
)

// declKinds sono i nodi che dichiarano un simbolo, per Python e TypeScript.
var declKinds = map[string]bool{
	"function_definition":    true,
	"class_definition":       true,
	"function_declaration":   true,
	"class_declaration":      true,
	"method_definition":      true,
	"interface_declaration":  true,
	"type_alias_declaration": true,
	"enum_declaration":       true,
	"variable_declarator":    true,
}

func languageFor(path string) *sitter.Language {
	switch filepath.Ext(path) {
	case ".py":
		return sitter.NewLanguage(tspython.Language())
	case ".ts":
		return sitter.NewLanguage(tsts.LanguageTypescript())
	case ".tsx":
		return sitter.NewLanguage(tsts.LanguageTSX())
	}
	return nil
}

// SymbolRanges restituisce le righe (1-based, fine inclusa) di ogni dichiarazione di `name` in src.
// Un nome qualificato ("B.run") vale solo per le dichiarazioni annidate in "B"; uno nudo per tutte.
// Il tipo di sorgente si ricava dall'estensione di path; per gli altri file non ci sono righe.
func SymbolRanges(path string, src []byte, name string) [][2]int {
	lang := languageFor(path)
	if lang == nil {
		return nil
	}
	parser := sitter.NewParser()
	defer parser.Close()
	if err := parser.SetLanguage(lang); err != nil {
		return nil
	}
	tree := parser.Parse(src, nil)
	if tree == nil {
		return nil
	}
	defer tree.Close()
	qual, base := "", name
	if i := strings.LastIndex(name, "."); i >= 0 {
		qual, base = name[:i], name[i+1:]
	}
	var out [][2]int
	for _, decl := range findDecls(tree.RootNode(), src, qual, base, "", nil) {
		out = append(out, [2]int{int(decl.StartPosition().Row) + 1, int(decl.EndPosition().Row) + 1})
	}
	return out
}

// findDecls cerca in profondità le dichiarazioni chiamate base. Con qual non vuoto valgono solo
// quelle il cui contenitore più vicino si chiama qual; scope è il nome del contenitore corrente.
// Vale anche per export_statement, perché il nodo interno è comunque un discendente.
func findDecls(n *sitter.Node, src []byte, qual, base, scope string, out []*sitter.Node) []*sitter.Node {
	inner := scope
	if declKinds[n.Kind()] {
		if nm := n.ChildByFieldName("name"); nm != nil {
			name := nm.Utf8Text(src)
			if name == base && (qual == "" || scope == qual) {
				out = append(out, rangeNode(n))
			}
			inner = name
		}
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		out = findDecls(n.NamedChild(i), src, qual, base, inner, out)
	}
	return out
}

// overlaps dice se l'hunk tocca una delle righe di ranges.
func overlaps(h Hunk, ranges [][2]int) bool {
	for _, r := range ranges {
		if h.End >= r[0] && h.Start <= r[1] {
			return true
		}
	}
	return false
}

// rangeNode sceglie il nodo di cui usare il range: l'intera istruzione per le variabili
// TS (const x = ...) e il decoratore incluso per le funzioni Python decorate.
func rangeNode(n *sitter.Node) *sitter.Node {
	p := n.Parent()
	if p == nil {
		return n
	}
	if n.Kind() == "variable_declarator" || p.Kind() == "decorated_definition" {
		return p
	}
	return n
}
