# autotag

## Overview
Pure-Go tag resolution package that cleans, normalizes, and filters candidate and existing tags, then matches candidates against existing tags via exact key equality, substring matching, or unigram/bigram cosine similarity to decide whether to reuse an existing tag or create a new one.

## Interface
- Types & constants: `Action` `[autotag.go:Action]`, `ReuseExisting` (`"reuse_existing"`) `[autotag.go:ReuseExisting]`, `CreateNew` (`"create_new"`) `[autotag.go:CreateNew]`, `Options` (`SimilarityThreshold`, `MaxTags`) `[autotag.go:Options]`, `Decision` (`Name`, `Action`, `Similarity`, `Source`) `[autotag.go:Decision]`.
- Functions: `Resolve(candidates []string, existing []string, opts Options) []Decision` `[autotag.go:Resolve]`.

## Invariants
- `Resolve` defaults `SimilarityThreshold <= 0` to `0.8` and `MaxTags <= 0` to `3`, emits at most `opts.MaxTags` decisions, and deduplicates emitted decisions by normalized key `[autotag.go:Resolve]`.
- `clean` trims and collapses whitespace, rejects empty tags or tags exceeding 32 runes, strips punctuation/symbols, replaces `"db"` with `"数据库"` and `"llm"` with `"大模型"`, strips generic suffixes in one pass, rejects keys shorter than 2 runes, and drops exact matches in `genericTags` `[autotag.go:clean]`, `[autotag.go:normalize]`, `[autotag.go:genericTags]`, `[autotag.go:genericSuffixes]`.
- `similarity` scores `1.0` on exact key match, `0.9` on substring match when the shorter key has at least 3 runes, and otherwise computes weighted unigram (`0.5`) + bigram (`1.0`) + short-key (`1.0` for `<= 4` runes) cosine similarity; candidates with `score >= opts.SimilarityThreshold` emit `ReuseExisting`, else `CreateNew` `[autotag.go:similarity]`, `[autotag.go:vectorize]`, `[autotag.go:cosine]`, `[autotag.go:Resolve]`.

## Side Effects
- None (uses read-only package lookup tables `genericTags` and `genericSuffixes` with no I/O or mutable state) `[autotag.go:genericTags]`, `[autotag.go:genericSuffixes]`.

## Verification
- Run: `cd backend && go test ./internal/autotag`
