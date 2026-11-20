package intent

import (
	"path/filepath"

	sitter "github.com/tree-sitter/go-tree-sitter"
	tspython "github.com/tree-sitter/tree-sitter-python/bindings/go"
	tsts "github.com/tree-sitter/tree-sitter-typescript/bindings/go"
)

// declKinds sono i nodi che dichiarano un simbolo, per Python e TypeScript.
var declKinds = map[string]bool{
	"function_definition":  true,
	"class_definition":     true,
	"function_declaration": true,
	"class_declaration":    true,
	"variable_declarator":  true,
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

// SymbolRange restituisce le righe (1-based, fine inclusa) della dichiarazione `name` in src.
// Il tipo di sorgente si ricava dall'estensione di path; per gli altri file ok è false.
func SymbolRange(path string, src []byte, name string) (start, end int, ok bool) {
	lang := languageFor(path)
	if lang == nil {
		return 0, 0, false
	}
	parser := sitter.NewParser()
	defer parser.Close()
	if err := parser.SetLanguage(lang); err != nil {
		return 0, 0, false
	}
	tree := parser.Parse(src, nil)
	if tree == nil {
		return 0, 0, false
	}
	defer tree.Close()
	decl := findDecl(tree.RootNode(), src, name)
	if decl == nil {
		return 0, 0, false
	}
	return int(decl.StartPosition().Row) + 1, int(decl.EndPosition().Row) + 1, true
}

// findDecl cerca in profondità la prima dichiarazione chiamata name; vale anche per
// export_statement, perché il nodo interno è comunque un discendente.
func findDecl(n *sitter.Node, src []byte, name string) *sitter.Node {
	if declKinds[n.Kind()] {
		if nm := n.ChildByFieldName("name"); nm != nil && nm.Utf8Text(src) == name {
			return rangeNode(n)
		}
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if found := findDecl(n.NamedChild(i), src, name); found != nil {
			return found
		}
	}
	return nil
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
