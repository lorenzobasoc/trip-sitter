package evidence

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// TestRun è l'esito dell'ultima esecuzione di un tool di test o di build nel giro.
type TestRun struct {
	Tool   string
	Passed int
	Failed int
	State  string // pass | fail | unknown
}

// cmdStart: il tool è un comando in posizione di comando (inizio, dopo && ; | o a capo), anche dietro npx,
// pnpm, yarn, uv run, poetry run, python -m o un percorso.
const cmdStart = `(?:^|&&|\|\||;|\||\n|\()\s*(?:[A-Za-z_]\w*=\S*\s+)*(?:(?:npx|pnpm(?:\s+exec)?|yarn|uv\s+run|poetry\s+run|(?:\S*/)?python3?\s+-m)\s+)?(?:\S*/)?`

// cmdEnd: dopo il nome del tool finisce la parola.
const cmdEnd = `(?:[\s;|&)]|$)`

var (
	ansiRe       = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	countRe      = regexp.MustCompile(`(\d+) (passed|failed|errors?)\b`) // riepilogo di pytest
	testsLine    = regexp.MustCompile(`^\s*Tests\b`)                     // riga "Tests" di vitest e jest
	suitesFailed = regexp.MustCompile(`(?m)^\s*Test (?:Suites|Files)\b.*\bfailed\b`)
	// ponytail: il comando si riconosce dal nome del tool; un comando che ne lancia due conta il primo.
	toolRes = []struct {
		tool string
		re   *regexp.Regexp
	}{
		{"pytest", regexp.MustCompile(cmdStart + `pytest` + cmdEnd)},
		{"vitest", regexp.MustCompile(cmdStart + `vitest` + cmdEnd)},
		{"jest", regexp.MustCompile(cmdStart + `jest` + cmdEnd)},
		{"tsc", regexp.MustCompile(cmdStart + `tsc` + cmdEnd)},
		{"vite build", regexp.MustCompile(cmdStart + `vite\s+build` + cmdEnd)},
		{"npm test", regexp.MustCompile(cmdStart + `npm\s+(?:run\s+)?test` + cmdEnd)},
		{"npm run build", regexp.MustCompile(cmdStart + `npm\s+run\s+build` + cmdEnd)},
	}
)

// ParseTests legge i comandi di test e build del giro; l'ultima esecuzione di ogni tool vince.
// Gli altri comandi non producono nulla.
func ParseTests(cmds []Command) []TestRun {
	var runs []TestRun
	for _, c := range cmds {
		tool := toolOf(c.Command)
		if tool == "" {
			continue
		}
		run := parseRun(tool, ansiRe.ReplaceAllString(c.Stdout+"\n"+c.Stderr, ""))
		if c.Failed { // PostToolUseFailure: il comando è uscito con errore, qualunque cosa dica l'output
			run.State = "fail"
		}
		if i := slices.IndexFunc(runs, func(r TestRun) bool { return r.Tool == tool }); i >= 0 {
			runs[i] = run
		} else {
			runs = append(runs, run)
		}
	}
	return runs
}

func toolOf(command string) string {
	for _, t := range toolRes {
		if t.re.MatchString(command) {
			return t.tool
		}
	}
	return ""
}

// parseRun legge l'esito di un tool dal suo output (già senza ANSI).
func parseRun(tool, out string) TestRun {
	run := TestRun{Tool: tool, State: "unknown"}
	switch tool {
	case "pytest":
		line := lastLine(out, countRe.MatchString)
		if line == "" {
			return run
		}
		run.Passed, run.Failed = counts(line)
		run.State = passFail(run, run.Failed > 0)
	case "vitest", "jest":
		line := lastLine(out, testsLine.MatchString)
		suiteFailed := suitesFailed.MatchString(out)
		if line == "" && !suiteFailed {
			return run
		}
		run.Passed, run.Failed = counts(line)
		run.State = passFail(run, run.Failed > 0 || suiteFailed)
	case "tsc":
		switch {
		case strings.Contains(out, "error TS"):
			run.State = "fail"
		case strings.TrimSpace(out) == "":
			run.State = "pass"
		}
	case "vite build":
		switch {
		case strings.Contains(out, "error during build"):
			run.State = "fail"
		case strings.Contains(out, "built in"):
			run.State = "pass"
		}
	case "npm test":
		// Il riepilogo è quello di jest o vitest, se c'è; senza, vale l'exit 0 (il PostToolUse scatta solo su successo).
		run = parseRun("jest", out)
		run.Tool = tool
		if run.State == "unknown" {
			run.State = "pass"
		}
	case "npm run build":
		run.State = "pass"
		if strings.Contains(out, "error TS") || strings.Contains(out, "error during build") {
			run.State = "fail"
		}
	}
	return run
}

// passFail: fail se failing, pass se passa almeno un test, altrimenti unknown.
func passFail(run TestRun, failing bool) string {
	switch {
	case failing:
		return "fail"
	case run.Passed > 0:
		return "pass"
	}
	return "unknown"
}

// lastLine è l'ultima riga di out che soddisfa ok; "" se non ce n'è.
func lastLine(out string, ok func(string) bool) string {
	last := ""
	for _, line := range strings.Split(out, "\n") {
		if ok(line) {
			last = line
		}
	}
	return last
}

// counts somma i passed e i failed (failed e error) di una riga di riepilogo.
func counts(line string) (passed, failed int) {
	for _, m := range countRe.FindAllStringSubmatch(line, -1) {
		n, _ := strconv.Atoi(m[1])
		if m[2] == "passed" {
			passed += n
		} else {
			failed += n
		}
	}
	return passed, failed
}
