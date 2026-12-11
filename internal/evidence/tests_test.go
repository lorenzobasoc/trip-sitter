package evidence

import "testing"

// one parses un solo comando con stdout e stderr dati.
func one(t *testing.T, command, stdout, stderr string) TestRun {
	t.Helper()
	runs := ParseTests([]Command{{Command: command, Stdout: stdout, Stderr: stderr}})
	if len(runs) != 1 {
		t.Fatalf("ParseTests(%q) = %d esecuzioni, attesa 1", command, len(runs))
	}
	return runs[0]
}

func TestParsePytestPass(t *testing.T) {
	got := one(t, "pytest -q", "42 passed in 8.2s", "")
	if want := (TestRun{Tool: "pytest", Passed: 42, State: "pass"}); got != want {
		t.Fatalf("got %+v, atteso %+v", got, want)
	}
}

func TestParsePytestFail(t *testing.T) {
	got := one(t, "pytest", "3 failed, 39 passed in 8s", "")
	if want := (TestRun{Tool: "pytest", Passed: 39, Failed: 3, State: "fail"}); got != want {
		t.Fatalf("got %+v, atteso %+v", got, want)
	}
}

func TestParsePytestErrorIsFail(t *testing.T) {
	if got := one(t, "pytest", "1 error in 0.2s", ""); got.State != "fail" || got.Failed != 1 {
		t.Fatalf("got %+v, atteso fail con Failed 1", got)
	}
}

func TestParseJestAndVitest(t *testing.T) {
	cases := []struct {
		command, stdout string
		want            TestRun
	}{
		{"npx vitest run", " Tests  41 passed (41)", TestRun{Tool: "vitest", Passed: 41, State: "pass"}},
		{"npx vitest run", " Tests  1 failed | 41 passed (42)", TestRun{Tool: "vitest", Passed: 41, Failed: 1, State: "fail"}},
		{"npx jest", "Tests:       3 failed, 39 passed, 42 total", TestRun{Tool: "jest", Passed: 39, Failed: 3, State: "fail"}},
		{"npx jest", "Tests:       42 passed, 42 total", TestRun{Tool: "jest", Passed: 42, State: "pass"}},
	}
	for _, c := range cases {
		if got := one(t, c.command, c.stdout, ""); got != c.want {
			t.Fatalf("%q: got %+v, atteso %+v", c.stdout, got, c.want)
		}
	}
}

func TestParseTscEmptyIsPass(t *testing.T) {
	if got := one(t, "npx tsc --noEmit", "", ""); got != (TestRun{Tool: "tsc", State: "pass"}) {
		t.Fatalf("got %+v, atteso pass", got)
	}
}

func TestParseTscError(t *testing.T) {
	got := one(t, "npx tsc --noEmit", "src/a.ts(3,5): error TS2322: Type 'number' is not assignable", "")
	if got.State != "fail" || got.Tool != "tsc" {
		t.Fatalf("got %+v, atteso fail", got)
	}
}

func TestParseViteBuild(t *testing.T) {
	if got := one(t, "npx vite build", "✓ built in 1.2s", ""); got != (TestRun{Tool: "vite build", State: "pass"}) {
		t.Fatalf("pass: got %+v", got)
	}
	if got := one(t, "vite build", "", "error during build:\nsrc/a.ts"); got.State != "fail" {
		t.Fatalf("fail: got %+v", got)
	}
	if got := one(t, "vite build", "transforming...", ""); got.State != "unknown" {
		t.Fatalf("altro: got %+v, atteso unknown", got)
	}
}

func TestParseStripsANSI(t *testing.T) {
	if got := one(t, "pytest", "\x1b[32m42 passed\x1b[0m in 1s", ""); got.State != "pass" || got.Passed != 42 {
		t.Fatalf("got %+v, atteso pass con 42 passed", got)
	}
	if got := one(t, "npx vitest", "\x1b[31m Tests  1 failed\x1b[39m | \x1b[32m41 passed\x1b[39m", ""); got.State != "fail" || got.Failed != 1 {
		t.Fatalf("vitest colorato: got %+v, atteso fail", got)
	}
}

func TestParseUnknownOutput(t *testing.T) {
	if got := one(t, "pytest", "collecting ... 42 items", ""); got != (TestRun{Tool: "pytest", State: "unknown"}) {
		t.Fatalf("got %+v, atteso unknown", got)
	}
}

func TestParseLastRunWins(t *testing.T) {
	runs := ParseTests([]Command{
		{Command: "pytest", Stdout: "3 failed, 39 passed in 8s"},
		{Command: "pytest", Stdout: "42 passed in 8s"},
	})
	if len(runs) != 1 || runs[0].State != "pass" {
		t.Fatalf("got %+v, atteso una sola esecuzione pass", runs)
	}
}

func TestParseIgnoresOtherCommands(t *testing.T) {
	runs := ParseTests([]Command{
		{Command: "ls -la", Stdout: "42 passed"},
		{Command: "python seed.py --rows 200", Stdout: "seed row 001 ok"},
		{Command: "pip install pytest", Stdout: "42 passed"},
		{Command: "cat pytest.ini", Stdout: "42 passed"},
		{Command: "grep -rn tsc src", Stdout: "error TS1"},
	})
	if len(runs) != 0 {
		t.Fatalf("got %+v, attese nessuna esecuzione", runs)
	}
}

// Il tool conta solo in posizione di comando: all'inizio, dopo && ; | o a capo, anche dietro un prefisso.
func TestParseToolInCommandPosition(t *testing.T) {
	cases := []struct{ command, stdout, tool string }{
		{"cd backend && python -m pytest -q", "1 passed", "pytest"},
		{"cd web; ./node_modules/.bin/tsc --noEmit", "", "tsc"},
		{"pnpm exec vitest run", " Tests  1 passed (1)", "vitest"},
		{"uv run pytest", "1 passed", "pytest"},
		{"npx vite build | tee build.log", "built in 1s", "vite build"},
		{"set -e\npytest", "1 passed", "pytest"},
		{"PYTHONPATH=. pytest", "1 passed", "pytest"},
		{"CI=true npx jest", "Tests: 1 passed", "jest"},
		{".venv/bin/python -m pytest", "1 passed", "pytest"},
		{"pytest;echo done", "1 passed", "pytest"},
		{"pytest|tail -5", "1 passed", "pytest"},
		{"(cd backend && pytest)", "1 passed", "pytest"},
	}
	for _, c := range cases {
		if got := one(t, c.command, c.stdout, ""); got.Tool != c.tool {
			t.Fatalf("%q: tool %q, atteso %q", c.command, got.Tool, c.tool)
		}
	}
}

// Una riga Test Suites o Test Files con "failed" è un fallimento, anche se la riga Tests passa.
func TestParseJestSuiteFailIsFail(t *testing.T) {
	cases := []struct{ name, command, stdout, state string }{
		{"jest suite fallita", "npx jest", "Test Suites: 1 failed, 1 passed, 2 total\nTests:       3 passed, 3 total", "fail"},
		{"vitest file fallito", "npx vitest run", "Test Files  1 failed | 3 passed (4)\n     Tests  10 passed (10)", "fail"},
		{"jest tutto verde", "npx jest", "Test Suites: 2 passed, 2 total\nTests:       5 passed, 5 total", "pass"},
	}
	for _, c := range cases {
		if got := one(t, c.command, c.stdout, ""); got.State != c.state {
			t.Fatalf("%s: stato %q, atteso %q", c.name, got.State, c.state)
		}
	}
}

// npm test e npm run build contano come tool: senza riepilogo l'esito è quello del comando (exit 0 se registrato).
func TestParseNpmTestAndBuild(t *testing.T) {
	if got := one(t, "npm test", "", ""); got != (TestRun{Tool: "npm test", State: "pass"}) {
		t.Fatalf("npm test senza riepilogo: got %+v, atteso pass", got)
	}
	if got := one(t, "npm test", "Tests:       3 failed, 39 passed, 42 total", ""); got.State != "fail" || got.Failed != 3 {
		t.Fatalf("npm test con jest: got %+v, atteso fail con 3 failed", got)
	}
	if got := one(t, "npm run build", "✓ built in 1.2s", ""); got != (TestRun{Tool: "npm run build", State: "pass"}) {
		t.Fatalf("npm run build: got %+v, atteso pass", got)
	}
	if got := one(t, "npm run build", "src/a.ts(3,5): error TS2322: x", ""); got.State != "fail" {
		t.Fatalf("npm run build con errori tsc: got %+v, atteso fail", got)
	}
}
