# cmd

## Overview
Groups standalone CLI utilities belonging to the `sourcedirectory` package for normalizing and synchronizing checked-in RSSHub source directory snapshots.

## Subdirectories & Boundaries
- `sync`: [./sync/README.md](./sync/README.md) - CLI entrypoint reading raw upstream RSSHub directory JSON from stdin and writing normalized `sourcedirectory.Directory` JSON to stdout via `sourcedirectory.Normalize`.
