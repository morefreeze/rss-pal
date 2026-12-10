# version

## Overview
Exposes the compile-time backend build version string constant.

## Interface
- Constant: `Version` (`"v0.0.4"`) `[version.go:Version]`.

## Invariants
- None.

## Side Effects
- None.

## Verification
- Run: `cd backend && go test ./internal/version`
