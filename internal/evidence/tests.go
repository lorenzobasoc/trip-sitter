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

var (
	ansiRe    = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	countRe   = regexp.MustCompile(`(\d+) (passed|failed|errors?)\b`) // riepilogo di pytest, vitest e jest
	testsLine = regexp.MustCompile(`^\s*Tests\b`)                     // riga "Tests" di vitest e jest
	// ponytail: il comando si riconosce dal nome del tool; un comando che ne lancia due conta il primo.
	toolRes = []struct {
		tool string
		re   *regexp.Regexp
	}{
		{"pytest", regexp.MustCompile(`\bpytest\b`)},
		{"vitest", regexp.MustCompile(`\bvitest\b`)},
		{"jest", regexp.MustCompile(`\bjest\b`)},
		{"tsc", regexp.MustCompile(`\btsc\b`)},
		{"vite build", regexp.MustCompile(`\bvite build\b`)},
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
	case "pytest", "vitest", "jest":
		line := summaryLine(tool, out)
		if line == "" {
			return run
		}
		run.Passed, run.Failed = counts(line)
		switch {
		case run.Failed > 0:
			run.State = "fail"
		case run.Passed > 0:
			run.State = "pass"
		}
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
	}
	return run
}

// summaryLine è l'ultima riga di riepilogo dell'output; "" se non ce n'è.
func summaryLine(tool, out string) string {
	last := ""
	for _, line := range strings.Split(out, "\n") {
		if tool == "pytest" && countRe.MatchString(line) || tool != "pytest" && testsLine.MatchString(line) {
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
