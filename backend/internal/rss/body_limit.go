package rss

import (
	"errors"
	"io"
	"net/http"
)

const maxFetchBodyBytes = 10 << 20

var ErrResponseTooLarge = errors.New("RSS/HTML response exceeds 10 MiB limit")

// Read before parsing: parsers may accept a complete document followed by an
// arbitrarily large suffix. Content-Length is only an early rejection hint;
// the streaming limit also covers chunked and transparently decoded gzip data.
func readFetchBody(resp *http.Response) ([]byte, error) {
	if resp.ContentLength > maxFetchBodyBytes {
		return nil, ErrResponseTooLarge
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFetchBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxFetchBodyBytes {
		return nil, ErrResponseTooLarge
	}
	return body, nil
}
