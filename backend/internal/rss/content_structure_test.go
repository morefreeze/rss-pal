package rss

import (
	"strings"
	"testing"
)

func TestFetchContentFromReader_OneNavPost(t *testing.T) {
	page := `<body class="single-post wp-theme-onenav"><main role="main">
		<div class="panel-body single">
			<p>This is the original article, with its first paragraph and its actual figures.</p>
			<img alt="Actual figure" src="/wp-content/themes/onenav/assets/images/t.png" data-src="/uploads/figure.webp">
			<p>This is the last paragraph of the actual article.</p>
		</div>
		<div class="posts-row"><article><h3>Related card, long enough to pass the minimum Markdown size on its own</h3>
			<img src="/wp-content/themes/onenav/assets/images/t1.svg" data-src="/uploads/related.webp">
		</article></div>
	</main></body>`
	got, err := (&ContentFetcher{}).FetchContentWithMetadataFromReaderURL(strings.NewReader(page), "https://example.com/post")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"first paragraph", "last paragraph", "![Actual figure](https://example.com/uploads/figure.webp)"} {
		if !strings.Contains(got.Content, want) {
			t.Errorf("missing %q in %q", want, got.Content)
		}
	}
	if strings.Contains(got.Content, "Related card") || strings.Contains(got.Content, "/assets/images/") {
		t.Errorf("included recommendations or placeholders: %q", got.Content)
	}
}

func TestFetchContentFromReader_MultipleArticleSections(t *testing.T) {
	page := `<main><h1>Course guide</h1>
		<article><p>First lesson has enough text to look like a complete article on its own.</p></article>
		<article><p>Second lesson is part of the same page.</p></article>
	</main>`
	got, err := (&ContentFetcher{}).FetchContentFromReader(strings.NewReader(page))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Course guide", "First lesson", "Second lesson"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
}

func TestFetchContentFromReader_PrefersExplicitBodyOverCards(t *testing.T) {
	page := `<main>
		<article><div class="entry-content"><p>The original post has a conventional body and enough text to display here.</p></div></article>
		<article><h3>A card for a different article</h3></article>
	</main>`
	got, err := (&ContentFetcher{}).FetchContentFromReader(strings.NewReader(page))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "The original post") || strings.Contains(got, "A card") {
		t.Fatalf("wrong content: %q", got)
	}
}
