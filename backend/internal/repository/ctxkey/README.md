# Repository Context Key

## Overview
Provides the shared context key constant and minimal getter interface used to pass a per-request `*sql.Tx` from `RLSTxMiddleware` to repository `WithCtx` helpers without introducing a Gin dependency into `internal/repository`.

## Interface
- `Tx` `[ctxkey.go:Tx]`: Context key constant (`"tx"`) under which `RLSTxMiddleware` stores the per-request `*sql.Tx`.
- `CtxGetter` `[ctxkey.go:CtxGetter]`: Minimal interface `{ Get(key string) (any, bool) }` structurally satisfied by `*gin.Context`.

## Invariants
- `Tx` is fixed to the string literal `"tx"` `[ctxkey.go:Tx]`.

## Side Effects
- None

## Verification
- Run: `cd backend && go test ./internal/repository/ctxkey`
