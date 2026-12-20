package publication

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"obblog/internal/markdown"
	"obblog/internal/vault"
)

func coverPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestArticleCoverGrantAndImportIsolation(t *testing.T) {
	s, v, notes, data := metadataFixture(t)
	const name = "post.md"
	const source = "---\npublicFields:\n  cover: {publishAttachment: unique.png}\n  sticky: true\n  summary: Published\n---\nHello"
	writeMetadataNote(t, notes, "unique.png", string(coverPNG(t)))
	writeMetadataNote(t, notes, name, source)
	a, _, err := s.SetWithChanges(v, name, true, nil, "", noteRevision(t, v, name))
	if err != nil || a.CoverBlob == "" || len(a.Assets) != 0 {
		t.Fatal(a, err)
	}
	old := a.PublicCoverURL()
	if !strings.HasPrefix(old, "/media/"+a.ID+"/") || strings.Contains(old, "unique") {
		t.Fatal(old)
	}
	if err := os.Symlink(filepath.Join(notes, "unique.png"), filepath.Join(notes, "alias.png")); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"../unique.png", "missing.png", "alias.png", "post.md"} {
		writeMetadataNote(t, notes, name, strings.Replace(source, "unique.png", bad, 1))
		if _, err := s.RefreshWithChanges(v, nil, "", nil); !errors.Is(err, ErrCover) {
			t.Fatal(err)
		}
		if got := s.Snapshot()[name]; got != a || got.PublicCoverURL() != old {
			t.Fatal("broken cover changed live snapshot")
		}
	}
	writeMetadataNote(t, notes, name, "---\npublicFields: {sticky: bad}\n---\n")
	if _, err := s.RefreshWithChanges(v, nil, "", nil); !errors.Is(err, markdown.ErrPublicFields) {
		t.Fatal(err)
	}
	reopened, err := Open(data, notes)
	if err != nil || reopened.Snapshot()[name].PublicCoverURL() != old {
		t.Fatal(err)
	}
	writeMetadataNote(t, notes, name, "---\ncover: unique.png\n---\nHello")
	if _, err := s.RefreshWithChanges(v, nil, "", nil); err != nil {
		t.Fatal(err)
	}
	if got := s.Snapshot()[name]; got.PublicCoverURL() != "" || got.Sticky || !got.Revised || got.Summary != "" {
		t.Fatal(got)
	}
	if f, _, err := s.OpenAsset(a.ID, a.CoverBlob); err == nil {
		f.Close()
		t.Fatal("cover still served after removing grant")
	}
	if err := v.CheckTypechoDirectory(true); err != nil {
		t.Fatal(err)
	}
	imported := TypechoPath("", 77)
	writeMetadataNote(t, notes, imported, source)
	_, err = s.ImportExternalNotes(v, "", []ImportNote{{ID: 77, Path: imported, PublishedAt: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), Revision: vault.Revision([]byte(source))}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.RefreshWithChanges(v, nil, "", nil); err != nil {
		t.Fatal(err)
	}
	got := s.Snapshot()[imported]
	if got.PublicCoverURL() != "" || len(got.Assets) != 0 {
		t.Fatal("import granted a vault file")
	}
}

func TestSiteImageBoundaries(t *testing.T) {
	s, _, notes, data := metadataFixture(t)
	image, err := s.SaveSiteImage(coverPNG(t))
	if err != nil {
		t.Fatal(err)
	}
	if !s.HasSiteMedia(image.URL) || s.HasSiteMedia("/site-media/../secret.png") {
		t.Fatal(image)
	}
	other, err := Open(data, t.TempDir())
	if err != nil || other.HasSiteMedia(image.URL) {
		t.Fatal("cross-site media", err)
	}
	if _, err := s.SaveSiteImage(make([]byte, vault.MaxImageSize+1)); !errors.Is(err, vault.ErrImageTooLarge) {
		t.Fatal(err)
	}
	fake := strings.Repeat("a", 64) + ".png"
	writeMetadataNote(t, notes, "private.png", "PRIVATE_BYTES")
	if err := os.Symlink(filepath.Join(notes, "private.png"), filepath.Join(s.dir, "site-media", fake)); err != nil {
		t.Fatal(err)
	}
	if s.HasSiteMedia("/site-media/" + fake) {
		t.Fatal("linked media served")
	}
	if rows, err := s.SiteImages(); err != nil || len(rows) != 1 || rows[0] != image {
		t.Fatal(rows, err)
	}
}

func TestCoverLinks(t *testing.T) {
	for _, value := range []string{"", "https://example.org:8443/cover.png", "/site-media/" + strings.Repeat("a", 64) + ".png"} {
		if !validCoverURL(value) {
			t.Errorf("rejected valid cover: %q", value)
		}
	}
	for _, value := range []string{"/local.png", "https://example.org:99999/cover.png", "https://example.org/%0A.png", "https://example.org/%5C.png", "https://example.org/\xff.png"} {
		if validCoverURL(value) {
			t.Errorf("accepted invalid cover: %q", value)
		}
	}
}
