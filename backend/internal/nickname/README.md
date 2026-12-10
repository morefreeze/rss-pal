# Nickname

## Overview
Enforces format bounds and local reserved-authority, profanity, and NSFW blocklists on newly written custom display names and QQ OAuth nicknames without altering historical reads or authentication identifiers.

## Interface
- `ErrFormat` `[policy.go:ErrFormat]`: Error `"昵称须为 1–32 个字符，不能包含控制字符"`.
- `ErrRestricted` `[policy.go:ErrRestricted]`: Error `"昵称包含保留名称或不当内容，请换一个"`.
- `QQFallback` `[policy.go:QQFallback]`: Constant `"QQ读者"` returned when a QQ OAuth nickname fails validation.
- `Validate(raw string) (string, error)` `[policy.go:Validate]`: Trims whitespace, validates custom display name format and blocklists, and returns the trimmed original spelling.
- `QQ(raw string) string` `[policy.go:QQ]`: Trims whitespace, validates a QQ OAuth nickname under QQ length/format rules and blocklists, and returns either the trimmed nickname or `QQFallback`.

## Invariants
- `Validate` requires trimmed text to be non-empty, valid UTF-8, `<= 32` runes, free of `unicode.IsControl` and `unicode.Cf` runes (`ErrFormat`), and not matching `restricted` (`ErrRestricted`), while preserving the accepted original spelling `[policy.go:Validate]`.
- `QQ` requires trimmed text to be non-empty, valid UTF-8, `<= 128` runes, free of `unicode.IsControl` and `unicode.Cf` runes other than U+200D (ZWJ) and U+200C (ZWNJ), and not matching `restricted`; any failure falls back to `QQFallback` (`"QQ读者"`) `[policy.go:QQ]`.
- Blocklist matching runs on a normalized comparison copy (`norm.NFKD`, `cases.Fold()`, stripping `unicode.IsMark`, and mapping Cyrillic/Greek lookalikes `а`/`α`→`a`, `ԁ`→`d`, `і`/`ι`→`i`, `м`→`m`, `о`/`ο`→`o`, `ѕ`→`s`); English terms are checked on both raw normalized and leetspeak-mapped text (`0→o, 1→i, 3→e, 4→a, 5→s, 7→t`) with non-`[a-z]` boundaries and optional separator punctuation, while Chinese terms are substring-matched against the letter/digit-only compact form `[policy.go:comparisonText]`, `[policy.go:restricted]`, `[policy.go:englishPatterns]`, `[policy.go:leet]`.

## Side Effects
- Package initialization compiles regex patterns via `regexp.MustCompile` and initializes `strings.Replacer` `[policy.go:englishPatterns]`, `[policy.go:leet]`.

## Verification
- Run: `cd backend && go test ./internal/nickname`
