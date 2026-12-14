package publication

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConcurrentPageAndMetadataWrites(t *testing.T) {
	data, source := t.TempDir(), t.TempDir()
	store, err := Open(data, source)
	if err != nil {
		t.Fatal(err)
	}
	old, err := store.CreatePage(PageInput{Slug: "about", Title: "About", Source: "body"})
	if err != nil {
		t.Fatal(err)
	}

	// Exercise the store lock directly, not the serial HTTP write middleware.
	metadata := store.Metadata()
	metadata.Title, metadata.Theme = "New site name", "dark"
	start := make(chan struct{})
	results := make(chan error, 2)
	go func() {
		<-start
		_, err := store.SetBlog(metadata)
		results <- err
	}()
	go func() {
		<-start
		_, err := store.UpdatePage(old.Slug, PageInput{Slug: "renamed", Title: "New page name", Source: "new body"}, old.Summary().Revision)
		results <- err
	}()
	close(start)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	written := store.Page("renamed")
	loaded, err := Open(data, source)
	if err != nil {
		t.Fatal(err)
	}
	page := loaded.Page("renamed")
	if page == nil || written == nil || page.Source != "new body" || !page.CreatedAt.Equal(old.CreatedAt) || page.Summary().Revision != written.Summary().Revision || loaded.Metadata() != metadata {
		t.Fatalf("writes did not persist independently: page=%+v metadata=%+v", page, loaded.Metadata())
	}
}

func TestFailedStandalonePageWriteLeavesStoreUnchanged(t *testing.T) {
	store, err := Open(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(store.dir, "publications.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreatePage(PageInput{Slug: "about", Title: "About", Source: "body"}); err == nil {
		t.Fatal("rename over directory unexpectedly succeeded")
	}
	if pages, _ := store.Pages(); len(pages) != 0 {
		t.Fatalf("failed write exposed an in-memory page: %v", pages)
	}
	entries, err := os.ReadDir(store.dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("temporary file not cleaned up: %v", entries)
	}
}
