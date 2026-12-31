package rss

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/mmcdole/gofeed"
)

const feedAccept = "application/rss+xml, application/atom+xml, application/xml, text/xml, text/html;q=0.9, */*;q=0.1"

var ErrFeedHumanVerification = errors.New("publisher requires human verification; no feed returned")

func feedChallenge(header http.Header, body []byte) bool {
	if strings.EqualFold(header.Get("cf-mitigated"), "challenge") {
		return true
	}
	head := bytes.ToLower(bytes.TrimSpace(body[:min(len(body), 16<<10)]))
	if !bytes.HasPrefix(head, []byte("<!doctype html")) && !bytes.HasPrefix(head, []byte("<html")) {
		return false
	}
	return bytes.Contains(head, []byte("/_labrador/pow/")) ||
		bytes.Contains(head, []byte("/cdn-cgi/challenge-platform/")) ||
		bytes.Contains(head, []byte("/__challenge/probes.js")) ||
		(bytes.Contains(head, []byte("aliyun_waf_aa")) && bytes.Contains(head, []byte("aliyun_waf_bb")))
}

// responseFeedChallenge inspects an error page without unbounded reads.
func responseFeedChallenge(resp *http.Response) bool {
	if feedChallenge(resp.Header, nil) {
		return true
	}
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusServiceUnavailable {
		return false
	}
	prefix, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(prefix), resp.Body), resp.Body}
	return feedChallenge(resp.Header, prefix)
}

// parseFeedDocument preserves the ordinary parser result unless an invalid
// URL aborts a real Atom document. Never repair a network redirect.
func (f *Fetcher) parseFeedDocument(body []byte) (*gofeed.Feed, error) {
	feed, err := f.parser.Parse(bytes.NewReader(body))
	var invalidURL *url.Error
	if errors.As(err, &invalidURL) {
		if cleaned := dropMalformedAtomLinks(body); cleaned != nil {
			return f.parser.Parse(bytes.NewReader(cleaned))
		}
	}
	return feed, err
}

// Use XML token boundaries and splice only invalid links, keeping all valid
// namespaces, xml:base declarations, entities and embedded HTML intact.
func dropMalformedAtomLinks(body []byte) []byte {
	const atom = "http://www.w3.org/2005/Atom"
	decoder := xml.NewDecoder(bytes.NewReader(body))
	var out []byte
	var end int64
	depth := 0
	for {
		start := decoder.InputOffset()
		token, err := decoder.Token()
		if err != nil {
			break
		}
		switch element := token.(type) {
		case xml.StartElement:
			if depth == 0 && (element.Name.Local != "feed" || element.Name.Space != atom) {
				return nil
			}
			depth++
			if element.Name != (xml.Name{Space: atom, Local: "link"}) {
				continue
			}
			for _, attr := range element.Attr {
				if attr.Name != (xml.Name{Local: "href"}) {
					continue
				}
				if _, err := url.Parse(strings.TrimSpace(attr.Value)); err != nil {
					if err := decoder.Skip(); err != nil {
						return nil
					}
					depth--
					out = append(out, body[end:start]...)
					end = decoder.InputOffset()
				}
				break
			}
		case xml.EndElement:
			depth--
		}
	}
	if end == 0 {
		return nil
	}
	return append(out, body[end:]...)
}
