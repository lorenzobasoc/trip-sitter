package intent

import "testing"

func TestImportOnlyPython(t *testing.T) {
	h := Hunk{File: "backend/app/main.py", Text: "+import os\n+from typing import Any"}
	if !IsImportOnly(h) {
		t.Fatal("import Python non riconosciuti come banali")
	}
}

func TestImportOnlyPythonMultiline(t *testing.T) {
	h := Hunk{File: "backend/app/main.py", Text: "+from x import (\n+    a,\n+    b,\n+)"}
	if !IsImportOnly(h) {
		t.Fatal("import Python tra parentesi non riconosciuti")
	}
}

func TestImportOnlyTypeScript(t *testing.T) {
	h := Hunk{File: "frontend/src/Cart.tsx", Text: "+import React from 'react';\n+import { useState } from \"react\";\n+import './style.css';"}
	if !IsImportOnly(h) {
		t.Fatal("import TypeScript non riconosciuti come banali")
	}
}

func TestImportOnlyTypeScriptMultiline(t *testing.T) {
	h := Hunk{File: "frontend/src/Cart.jsx", Text: "+import {\n+  a,\n+  b as c,\n+} from './x';"}
	if !IsImportOnly(h) {
		t.Fatal("import TypeScript su più righe non riconosciuti")
	}
}

func TestMixedHunkIsNotTrivial(t *testing.T) {
	py := Hunk{File: "backend/app/main.py", Text: "+import os\n+x = 1"}
	ts := Hunk{File: "frontend/src/Cart.ts", Text: "+import os from 'os';\n+const x = 1;"}
	if IsImportOnly(py) || IsImportOnly(ts) {
		t.Fatal("un hunk misto con codice è considerato banale")
	}
}

func TestBlankLinesIgnored(t *testing.T) {
	h := Hunk{File: "backend/app/main.py", Text: "+import os\n+\n+import sys"}
	if !IsImportOnly(h) {
		t.Fatal("le righe vuote non devono far fallire un hunk di import")
	}
}

func TestUnknownExtensionNeverTrivial(t *testing.T) {
	h := Hunk{File: "cmd/main.go", Text: "+import \"fmt\""}
	if IsImportOnly(h) {
		t.Fatal("un'estensione sconosciuta non è mai banale")
	}
}

func TestRemovedImportIsTrivial(t *testing.T) {
	h := Hunk{File: "backend/app/main.py", Text: "-import os"}
	if !IsImportOnly(h) {
		t.Fatal("un import rimosso è banale")
	}
}

func TestImportLineWithSecondStatementIsNotTrivial(t *testing.T) {
	for _, h := range []Hunk{
		{File: "backend/app/main.py", Text: "+import os; os.system(\"x\")"},
		{File: "backend/app/main.py", Text: "+from a import b; evil()"},
		{File: "frontend/src/app.ts", Text: "+import a from 'a'; evil(); import b from 'b'"},
	} {
		if IsImportOnly(h) {
			t.Fatalf("%q considerato banale: la riga ha più istruzioni", h.Text)
		}
	}
}

func TestImportLineWithOneTrailingSemicolonIsTrivial(t *testing.T) {
	for _, h := range []Hunk{
		{File: "backend/app/main.py", Text: "+import os;  # solo un commento"},
		{File: "frontend/src/app.ts", Text: "+import a from 'a'; // commento"},
	} {
		if !IsImportOnly(h) {
			t.Fatalf("%q non riconosciuto come banale", h.Text)
		}
	}
}
