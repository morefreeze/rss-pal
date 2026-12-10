# ShareToken

## Overview
Generates and validates 12-character Base62 short codes (`shortcode.go`) and handles generation, HMAC-SHA256 signing, canonical verification, and legacy SHA-256 digesting of article share tokens (`signer.go`).

## Interface
- `ShortCodeLength` `[shortcode.go:ShortCodeLength]`: Constant `12`.
- `NewShortCode() (string, error)` `[shortcode.go:NewShortCode]`: Generates a uniform random 12-character Base62 short code.
- `IsValidShortCode(code string) bool` `[shortcode.go:IsValidShortCode]`: Checks whether `code` is a valid 12-character ASCII Base62 string.
- `Signer` / `NewSigner(secret string) (*Signer, error)` `[signer.go:Signer]`, `[signer.go:NewSigner]`: HMAC-SHA256 share token signer and verifier.
- `NewPublicID() (string, error)` `[signer.go:NewPublicID]`: Generates 16 random bytes formatted as 32 lowercase hex characters.
- `(*Signer).Sign(publicID string) string` `[signer.go:Signer.Sign]`: Produces `"v1_" + publicID + "_" + base64RawURL(HMAC-SHA256(secret, "v1:"+publicID))`.
- `(*Signer).Parse(token string) (value string, legacy bool, err error)` `[signer.go:Signer.Parse]`: Recognizes legacy 8-character alphanumeric tokens or verifies signed `v1` tokens and extracts `publicID`.
- `LegacyDigest(token string) string` `[signer.go:LegacyDigest]`: Returns the lowercase hex SHA-256 digest of a legacy token.

## Invariants
- `newShortCode` uses rejection sampling with `shortCodeLimit = 248` (`256 - 256%62`) so bytes `>= 248` are discarded for unbiased Base62 output; `IsValidShortCode` requires `len(code) == 12` with all bytes in `[0-9A-Za-z]` `[shortcode.go:newShortCode]`, `[shortcode.go:IsValidShortCode]`.
- `NewSigner` rejects secrets shorter than 32 bytes (`minimumSecretBytes = 32`); `NewPublicID` always emits 32 hex characters (16 random bytes) `[signer.go:NewSigner]`, `[signer.go:NewPublicID]`.
- `Signer.Parse` checks legacy format first (`len(token) == 8` ASCII `[a-zA-Z0-9]` returns `(token, true, nil)` without HMAC verification); signed tokens must have 3 `_`-separated parts with prefix `"v1"`, a 32-char valid hex `publicID`, strictly canonical `base64.RawURLEncoding` signature (round-trip identical after `Strict().DecodeString`), and constant-time `hmac.Equal` match against `HMAC-SHA256(secret, "v1:"+publicID)` `[signer.go:Signer.Parse]`, `[signer.go:isLegacyToken]`, `[signer.go:Signer.signature]`.

## Side Effects
- Reads cryptographic randomness from `crypto/rand.Reader` in `NewShortCode` and `NewPublicID` `[shortcode.go:NewShortCode]`, `[shortcode.go:newShortCode]`, `[signer.go:NewPublicID]`.

## Verification
- Run: `cd backend && go test ./internal/sharetoken`
