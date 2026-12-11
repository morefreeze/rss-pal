package main

import "testing"

func TestResolveLinkChildTitleAndContent(t *testing.T) {
	tests := []struct {
		name          string
		existingTitle string
		fetchedTitle  string
		url           string
		content       string
		wantTitle     string
		wantContent   string
	}{
		{
			name:          "preserves parent curated title without duplicating leading heading",
			existingTitle: "数字战争的一种起源",
			fetchedTitle:  "THE LAST THING THEY SAID",
			url:           "https://socialhome.network/content/31594834",
			content:       "## THE LAST THING THEY SAID\n\nStory body.",
			wantTitle:     "",
			wantContent:   "## THE LAST THING THEY SAID\n\nStory body.",
		},
		{
			name:          "preserves parent curated title and prepends fetched title when missing from body",
			existingTitle: "数字战争的一种起源",
			fetchedTitle:  "The Last Thing They Said",
			url:           "https://socialhome.network/content/31594834",
			content:       "The first warning came from a phone.",
			wantTitle:     "",
			wantContent:   "# The Last Thing They Said\n\nThe first warning came from a phone.",
		},
		{
			name:          "preserves parent curated title and never prepends generic site shell name",
			existingTitle: "数字战争的一种起源",
			fetchedTitle:  "Socialhome",
			url:           "https://socialhome.network/content/31594834",
			content:       "The first warning came from a phone.",
			wantTitle:     "",
			wantContent:   "The first warning came from a phone.",
		},
		{
			name:          "preserves parent curated title without prepending identical title",
			existingTitle: "How Consensus Works",
			fetchedTitle:  "How Consensus Works",
			url:           "https://example.org/consensus",
			content:       "Body paragraph.",
			wantTitle:     "",
			wantContent:   "Body paragraph.",
		},
		{
			name:          "replaces raw URL child title with fetched article title",
			existingTitle: "https://example.org/consensus",
			fetchedTitle:  "How Consensus Works",
			url:           "https://example.org/consensus",
			content:       "Body paragraph.",
			wantTitle:     "How Consensus Works",
			wantContent:   "Body paragraph.",
		},
		{
			name:          "replaces generic anchor placeholder with fetched article title",
			existingTitle: "原文链接",
			fetchedTitle:  "How Consensus Works",
			url:           "https://example.org/consensus",
			content:       "Body paragraph.",
			wantTitle:     "How Consensus Works",
			wantContent:   "Body paragraph.",
		},
		{
			name:          "does not overwrite generic anchor with bare site shell name",
			existingTitle: "原文链接",
			fetchedTitle:  "Socialhome",
			url:           "https://socialhome.network/content/31594834",
			content:       "Body paragraph.",
			wantTitle:     "",
			wantContent:   "Body paragraph.",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotTitle, gotContent := resolveLinkChildTitleAndContent(tc.existingTitle, tc.fetchedTitle, tc.url, tc.content)
			if gotTitle != tc.wantTitle {
				t.Errorf("title = %q, want %q", gotTitle, tc.wantTitle)
			}
			if gotContent != tc.wantContent {
				t.Errorf("content = %q, want %q", gotContent, tc.wantContent)
			}
		})
	}
}
