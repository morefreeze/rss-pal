# Frontend Build Scripts (`frontend/scripts`)

## Overview
Contains standalone Node.js build utility scripts for the frontend packaging pipeline, specifically a zero-dependency uncompressed (STORE) ZIP archiver for bundling browser extension directories.

## Interface
- CLI entrypoint: `node scripts/create-extension-zip.mjs <input-dir> <output.zip>` `[create-extension-zip.mjs:main]`.
- Internal archive helpers: `[create-extension-zip.mjs:crc32]`, `[create-extension-zip.mjs:dosDateTime]`, `[create-extension-zip.mjs:u16]`, `[create-extension-zip.mjs:u32]`, `[create-extension-zip.mjs:walk]`.

## Invariants
- Required CLI arguments: throws `Error('usage: node scripts/create-extension-zip.mjs <input-dir> <output.zip>')` at load time if either `<input-dir>` or `<output.zip>` is missing `[create-extension-zip.mjs:inputDir]`.
- Deterministic regular-file archive layout: `[create-extension-zip.mjs:walk]` sorts entries with `localeCompare`, normalizes path separators to `/`, recurses into subdirectories, includes regular files only (`item.isFile()`), and `[create-extension-zip.mjs:main]` prefixes every UTF-8 entry path with `${path.basename(path.resolve(inputDir))}/`.
- Uncompressed 32-bit ZIP format: emits STORE method (`0`), version `20`, flags `0`, IEEE CRC-32 (`0xedb88320`), DOS timestamps clamped to year `>= 1980`, and standard local/central/EOCD headers (`0x04034b50`, `0x02014b50`, `0x06054b50`) `[create-extension-zip.mjs:crc32]`, `[create-extension-zip.mjs:dosDateTime]`, `[create-extension-zip.mjs:main]`.

## Side Effects
- Reads directory trees, file metadata, and file contents from `<input-dir>` (`readdir`, `stat`, `readFile`) `[create-extension-zip.mjs:walk]`, `[create-extension-zip.mjs:main]`.
- Writes the generated ZIP binary to `<output.zip>` via `writeFile` immediately on module execution (`await main()`) `[create-extension-zip.mjs:main]`.

## Verification
- Run: `cd frontend && npm run check`
