<p align="center">
  <img src=".github/assets/banner.png" alt="trip-sitter" width="640">
</p>

<p align="center">
  <strong>Review what your coding agent actually changed, before you open the PR</strong>
</p>

<p align="center">
  <strong>Observed behavior • Component previews • Agent feedback loop</strong><br>
  <sub>trip-sitter runs your app before and after the agent's change, shows what differs on one local page, and sends your decision back to the agent.</sub>
</p>

<p align="center">
  <a href="#commands">Commands</a> · <a href="#install">Install</a> · <a href="#how-it-works">How it works</a> · <a href="#configuration">Configuration</a> · <a href="#status">Status</a>
</p>

# trip-sitter

When you hand work on a FastAPI + React app to a coding agent, the diff tells you what the agent wrote, not what your app now does. trip-sitter answers the second question. It starts the base and head versions of your app, replays the same requests against both, renders the changed React components side by side, and puts the differences on a single page next to what the agent said it was doing.

**It plugs directly into Claude Code** through a `Stop` hook, two hooks that record the commands the agent runs, and an MCP server. When the agent stops, a review round starts. You decide, and the agent receives your feedback.

Everything runs on your machine. Your code goes only to the Claude API your agent already uses.

## The review page

<p align="center">
  <img src=".github/assets/review-change.png" alt="The review page: one change at a time, with its diff, the before and after behavior and your comments" width="900">
  <br><sub>One change at a time: the code, what the app did before and after, and a single button to approve it.</sub>
</p>

### Behavior, not just lines

The same requests hit the base and the head backend, and the responses are compared field by field. Each difference gets a relevance, so a removed field is not buried under a reordered list.

| Relevance | What it covers |
|---|---|
| **High** | a field disappeared, a value or a status changed, an endpoint was removed |
| **Medium** | a field was added, SQL queries or outgoing calls changed, a new endpoint appeared |
| **Low** | the same items in a different order |

Fields that differ even between two runs of the same code (current time, random ids) are filtered out as noise, and after you approve the same difference a few times, trip-sitter proposes a rule to ignore it. Requests are generated from your OpenAPI schema with Schemathesis.

### Components, before and after

Changed React components are shown with the base and the head in two frames, with your app's global CSS, driven by fixture scenarios and the responses recorded in the round. Each comparison can be opened full width. Alt+click an element to comment on it.

### Intents and undeclared changes

The agent declares what it is doing (`declare_change`) and trip-sitter groups the diff by those intents. Diff hunks that no intent claims show up as **undeclared changes**, so nothing slips in unexplained. Commands the agent ran are recorded and shown with their output.

### An AI reviewer, checked against the facts

A reviewer reads the change and reports findings. trip-sitter weighs each finding against what was actually observed: confirmed by a difference, left unverified, or a difference the reviewer did not mention.

### Rounds

You approve the round or send it back with your comments, and the agent gets them through `get_review_feedback`. In the next round you see only what is new, and approved differences stay approved.

---

## Commands

<sub>You rarely run these by hand: the hooks start a round when the agent stops.</sub>

### Setup

```bash
# Create .trip-sitter.json and keep trip-sitter's state out of git
trip-sitter init
```

### Review

```bash
# Run a review round now and open the page
trip-sitter review

# What the Stop hook runs (the agent waits for your decision)
trip-sitter review --hook
```

### Agent side

```bash
# MCP server exposing declare_change and get_review_feedback
trip-sitter mcp

# Records the commands the agent ran, failed ones included (PostToolUse and PostToolUseFailure hooks)
trip-sitter hook post-tool-use
```

## AI built in

The reviewer runs `claude -p` with read-only tools. Change the command or turn it off with the `reviewer` section of the [configuration](#configuration). A reviewer failure never blocks a round.

---

## Install

You need Go 1.24 or later and a C compiler (the tree-sitter bindings use cgo). The app you review needs `git`, a Python environment with `uvicorn` and `schemathesis`, and Node for the frontend. The agent is Claude Code.

```bash
git clone https://github.com/lorenzobasoc/trip-sitter
cd trip-sitter
go install ./cmd/trip-sitter    # installs into $(go env GOPATH)/bin
```

Then, in the project you want to review:

```bash
trip-sitter init
```

`init` writes `.trip-sitter.json` and prints what is left to do. It does not touch your Claude Code settings.

**1. Add the hooks** to `.claude/settings.json` (or `.claude/settings.local.json`):

```json
{
  "hooks": {
    "Stop": [
      { "hooks": [{ "type": "command", "command": "trip-sitter review --hook", "timeout": 1800 }] }
    ],
    "PostToolUse": [
      { "matcher": "Bash", "hooks": [{ "type": "command", "command": "trip-sitter hook post-tool-use" }] }
    ],
    "PostToolUseFailure": [
      { "matcher": "Bash", "hooks": [{ "type": "command", "command": "trip-sitter hook post-tool-use" }] }
    ]
  }
}
```

**2. Register the MCP server:**

```bash
claude mcp add trip-sitter -- trip-sitter mcp
```

**3. Start Claude Code from an environment where your backend runs** (for example with your virtualenv active). trip-sitter starts the backend with the `PATH` of the environment it was launched from.

**Try it:** ask the agent for a small change. When it stops, the review page opens at `http://127.0.0.1:18100/`.

---

## How it works

```
Agent finishes its turn
  -> Stop hook runs `trip-sitter review --hook`; the agent waits
  -> base_ref is checked out in .trip-sitter/worktrees/base
  -> the backend starts on base and on head
  -> Schemathesis generates requests from the OpenAPI schema
  -> both backends answer the same requests; responses, SQL queries and outgoing calls are compared
  -> changed components are rendered in two preview servers, base and head
  -> the AI reviewer reads the change; its findings are matched against the differences
  -> the page opens at http://127.0.0.1:18100/
  -> you approve, or send comments back
  -> the agent reads them with get_review_feedback and corrects; the next round shows what is new
```

The first round takes about 25 seconds, including the AI reviewer. All state lives in `<project>/.trip-sitter/`, which `init` adds to `.git/info/exclude`. trip-sitter does not modify tracked files of your project.

## Configuration

`.trip-sitter.json` at the project root. A minimal one:

```json
{
  "base_ref": "main",
  "copy_files": ["backend/.env"],
  "backend": {
    "dir": "backend",
    "start": "uvicorn app.main:app --port {port}",
    "reset_db": "python seed.py"
  },
  "frontend": {
    "dir": "frontend",
    "components": "src/components"
  }
}
```

| Key | Default | Description |
|---|---|---|
| `base_ref` | `HEAD` | Git ref used as the base |
| `copy_files` | none | Files (such as `.env`) copied into the base worktree |
| `headers` | none | Headers added to every request |
| `backend.dir` | | Backend folder, also used to tell backend changes from frontend ones |
| `backend.start` | | Command that starts the backend; `{port}` is replaced |
| `backend.reset_db` | none | Command run in `backend.dir` to reset the database |
| `backend.env` | none | Environment variables for the backend, overriding yours. Use it to pin a fixed data source, so live data does not show up as differences |
| `backend.health` | `/health` | Health check path |
| `backend.openapi` | `/openapi.json` | OpenAPI schema path |
| `backend.port` | `18080` | Backend port |
| `backend.max_examples` | `5` | Examples Schemathesis generates per endpoint |
| `frontend.dir` | | Frontend folder |
| `frontend.components` | | Components folder, relative to `frontend.dir` |
| `frontend.ports` | `[18101, 18102]` | Preview ports for base and head |
| `reviewer.command` | `claude -p --output-format json --allowedTools Read,Grep,Glob` | Command that runs the AI reviewer |
| `reviewer.disabled` | `false` | Turn the AI reviewer off |

## Status

trip-sitter is early. It has been validated end to end on a sample FastAPI + React app and not yet on a real project.

- Supported stack: FastAPI backend and React (Vite) frontend.
- The review page is in English. You approve each change on its own, or a whole intent group. The round is decided once, on the Recap: SEND BACK when comments are open, APPROVE ROUND when there are none. APPROVE ROUND can be undone for 10 seconds, before the agent gets the decision.
- The verdict (not ready, check, ready) is one line on the Recap. It does not block the agent's `Stop`, and its rules are provisional.
- Known limit: affected components are found from relative imports only (`./` and `../`). Path aliases such as `@/` and re-exports are not resolved, so a component that reaches a change only through them is not listed.
- One review page per machine: the page listens on a fixed port, so two projects cannot be reviewed at the same time yet.

## Development

```bash
make testdeps     # Python venv and npm install for the sample app (needs uv and npm)
go build ./...
go vet ./...
go test ./...
```

`testdata/sampleapp` is the FastAPI + React sample used for the end-to-end tests.

## License

[MIT](LICENSE). The bundled fonts are under the [SIL Open Font License](internal/web/static/fonts/OFL.txt).
