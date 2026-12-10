package feedback

import "strings"

// RedactPageURL replaces share capability tokens in a page URL with stable
// placeholders: /share/<token> becomes /share/:token and /s/<code> becomes
// /s/:code. It accepts relative paths and absolute http(s) URLs; the scheme
// and host are preserved, and any query/fragment suffix on the token segment
// is kept so only the bearer secret itself is removed. The result is
// idempotent.
func RedactPageURL(raw string) string {
	if raw == "" {
		return raw
	}
	prefix, rest := "", raw
	if i := strings.Index(raw, "://"); i >= 0 {
		hostStart := i + 3
		j := strings.IndexByte(raw[hostStart:], '/')
		if j < 0 {
			return raw
		}
		prefix, rest = raw[:hostStart+j], raw[hostStart+j:]
	}
	segments := strings.Split(rest, "/")
	for i := 0; i+1 < len(segments); i++ {
		var placeholder string
		switch segments[i] {
		case "share":
			placeholder = ":token"
		case "s":
			placeholder = ":code"
		default:
			continue
		}
		next := segments[i+1]
		cut := strings.IndexAny(next, "?#")
		token, suffix := next, ""
		if cut >= 0 {
			token, suffix = next[:cut], next[cut:]
		}
		if token == "" {
			continue
		}
		segments[i+1] = placeholder + suffix
		i++
	}
	return prefix + strings.Join(segments, "/")
}
