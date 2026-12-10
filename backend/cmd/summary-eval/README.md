# summary-eval

## Overview
Database-free LLM summary evaluation experiment runner backed by `internal/summaryeval`. Supports offline frozen-suite validation (`--validate`) and hard-capped live generation and optional semantic grading runs (`--live`, `--grade`) that persist redacted private JSON evaluation artifacts.

## Interface
- CLI flags `[main.go:execute]`:
  - Mode & integrity: `--validate` (`bool`, offline suite validation) `[main.go:--validate]`, `--live` (`bool`, enable bounded live requests) `[main.go:--live]`, `--grade` (`bool`, run calibrated semantic model grading) `[main.go:--grade]`, `--suite-file` (`string`) `[main.go:--suite-file]`, `--suite-sha256` (`string`) `[main.go:--suite-sha256]`, `--expected-revision` (40-hex clean embedded VCS revision check) `[main.go:--expected-revision]`.
  - Budget, output & timeout: `--max-calls` (`int`, `1..256`) `[main.go:--max-calls]`, `--out` (`string`, new private JSON artifact path) `[main.go:--out]`, `--timeout` (`time.Duration`, default `15m`) `[main.go:--timeout]`.
  - Model & case selection: `--model` (default `AI_MODEL` or `ai.DefaultModel`) `[main.go:--model]`, `--base-url` (default `AI_BASE_URL`) `[main.go:--base-url]`, `--judge-model` (default `SUMMARY_EVAL_JUDGE_MODEL`) `[main.go:--judge-model]`, `--judge-base-url` (default `SUMMARY_EVAL_JUDGE_BASE_URL`) `[main.go:--judge-base-url]`, `--cases` (CSV case IDs) `[main.go:--cases]`, `--split` (`all`, `train`, `held_out`) `[main.go:--split]`, `--routes` (CSV routes: `default`, `stream`, `custom`, `custom-stream`, `vision`, `vision-stream`) `[main.go:--routes]`, `--images` (CSV JPEG paths) `[main.go:--images]`, `--brief-template-file` `[main.go:--brief-template-file]`, `--detailed-template-file` `[main.go:--detailed-template-file]`.
- Environment variables read directly: `AI_API_KEY`, `AI_MODEL`, `AI_BASE_URL`, `SUMMARY_EVAL_JUDGE_API_KEY`, `SUMMARY_EVAL_JUDGE_MODEL`, `SUMMARY_EVAL_JUDGE_BASE_URL` (no API key CLI flags and no implicit `.env` loading) `[main.go:execute]`.
- Entrypoints and helpers: `main`, `execute`, `envOr`, `csv`, `readTemplate`, `sourceRevision`, `resolveSourceRevision`, `validRevision`, `checkExpectedRevision`, `buildRevision` `[main.go:main]`, `[main.go:execute]`, `[main.go:envOr]`, `[main.go:csv]`, `[main.go:readTemplate]`, `[main.go:sourceRevision]`, `[main.go:resolveSourceRevision]`, `[main.go:validRevision]`, `[main.go:checkExpectedRevision]`, `[main.go:buildRevision]`.

## Invariants
- Secret and argument redaction: silences `FlagSet` error output via `FlagSet.SetOutput(io.Discard)` so parse failures do not echo argument values, and supplies API keys to `summaryeval.SaveArtifact` for redaction `[main.go:execute]`.
- Strict flag & mode validation: rejects positional arguments (`f.NArg() != 0`), forbids combining `--validate` with `--live`, `--grade`, or `--expected-revision`, rejects `--suite-sha256` without a non-empty `--suite-file`, and requires `--suite-sha256` whenever `--live` uses `--suite-file` `[main.go:execute]`.
- Bounded live execution: requires `--live`, `1 <= --max-calls <= 256`, non-empty `--out`, and `--timeout > 0`, and checks `os.Lstat(*out)` before making any live calls so existing artifact paths are never overwritten `[main.go:execute]`.
- Embedded revision verification (`--expected-revision`): validates exact 40 lowercase hex characters (`validRevision`) and inspects ONLY `debug.ReadBuildInfo()` (`vcs.revision` and `vcs.modified == "false"`), rejecting missing, dirty, or mismatched binaries without consulting working-tree git `[main.go:--expected-revision]`, `[main.go:validRevision]`, `[main.go:checkExpectedRevision]`, `[main.go:buildRevision]`.
- Provenance resolution (`resolveSourceRevision`): prefers embedded `debug.BuildInfo` VCS info and falls back to `git rev-parse HEAD` / `git status --porcelain` (or `("unknown", true)` on error) `[main.go:sourceRevision]`, `[main.go:resolveSourceRevision]`.
- Template files read by `readTemplate` are capped at 64 KiB (`(64<<10)+1`) and must not be empty/whitespace-only `[main.go:readTemplate]`.
- Traps `os.Interrupt`/`syscall.SIGTERM` via `signal.NotifyContext` and enforces `--timeout` via `context.WithTimeout`; never connects to a database `[main.go:main]`, `[main.go:execute]`.

## Side Effects
- Reads external suite JSON files (`summaryeval.LoadSuiteFile`), stats `--out` (`os.Lstat`), and reads optional custom template files `[main.go:execute]`, `[main.go:readTemplate]`.
- Executes `git rev-parse HEAD` and `git status --porcelain` subprocesses only when embedded `debug.BuildInfo` lacks a valid `vcs.revision` `[main.go:sourceRevision]`, `[main.go:resolveSourceRevision]`.
- Performs bounded external LLM generation/grading HTTP calls via `summaryeval.Run` in `--live` mode and writes the redacted artifact file to `--out` via `summaryeval.SaveArtifact` `[main.go:execute]`.
- Writes summary/status lines to stdout and errors to stderr; exits `0` on `--help`, `--validate`, or `--live` with `artifact.Status == "graded_pass"`, exits `2` on completed `--live` runs with any other status, and exits `1` on errors `[main.go:main]`, `[main.go:execute]`.

## Verification
- Run: `cd backend && go test ./cmd/summary-eval`
