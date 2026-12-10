# Registration Policy

## Overview
Implements the server-owned registration invitation policy that decides which share-link owner user IDs are allowed to invite new accounts.

## Interface
- `Policy` `[policy.go:Policy]`: Value type storing policy mode and allowed owner IDs; zero value fails closed.
- `Parse(mode, owners string) Policy` `[policy.go:Parse]`: Parses the configured registration mode and comma-separated owner ID list into a `Policy`.
- `(Policy).Allows(owner int) bool` `[policy.go:Policy.Allows]`: Evaluates whether `owner` is permitted to invite registrations.

## Invariants
- Zero-value `Policy` denies all owners `[policy.go:Policy]`.
- When `mode == "selected_owners"`, every comma-separated token (after `strings.TrimSpace`) must parse as a positive integer (`id > 0`); any empty token, parse error, or non-positive ID fails closed by returning zero-value `Policy{}`; for other modes, `owners` is ignored `[policy.go:Parse]`.
- `Allows(owner)` returns `true` only when `owner > 0` and either `mode == "all"` or (`mode == "selected_owners"` and `owner` is in `owners`); all other modes deny every owner `[policy.go:Policy.Allows]`.

## Side Effects
- None

## Verification
- Run: `cd backend && go test ./internal/registrationpolicy`
