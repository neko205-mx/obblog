package web

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"obblog/internal/publication"
)

func importPlanForTest(t *testing.T, h http.Handler, site, checksum string) typechoImportPlan {
	t.Helper()
	action := "/preview"
	if checksum != "" {
		action = "/apply"
	}
	w := typechoRequest(t, h, typechoEndpoint+action, sampleTypechoSQL, checksum, "", site)
	return decodePageResponse[typechoImportPlan](t, w, 200)
}

func TestTypechoImportRenameAndReimport(t *testing.T) {
	for _, tc := range []struct {
		name     string
		existing bool
	}{{"first publication", false}, {"existing publications", true}} {
		t.Run(tc.name, func(t *testing.T) {
			a, dir, _, device := gitApp(t)
			if tc.existing {
				publishForTest(t, a, "note.md", nil)
			}
			h := testHandler(t, a)
			p := importPlanForTest(t, h, "", "")
			result := importPlanForTest(t, h, "", p.Checksum)
			head := gitCmd(t, dir, "rev-parse", "HEAD")
			if result.Summary.Imported != 2 || a.publications.Head() != head {
				t.Fatalf("missing import watermark: %+v", result)
			}
			original := result.Posts[0]
			gitCmd(t, device, "pull", "--ff-only")
			const moved = "moved.md"
			gitCmd(t, device, "mv", original.Path, moved)
			gitCmd(t, device, "commit", "-m", "Rename imported post")
			gitCmd(t, device, "push")
			if w := editRequest(h, "POST", "/admin/api/git/pull", nil); w.Code != 200 {
				t.Fatal(w.Body.String())
			}
			// Load from disk: the old path is gone, not a hint to the importer.
			reopened := reopenRuntime(t, a.dataDir).app
			h = testHandler(t, reopened)
			article := reopened.publications.Snapshot()[moved]
			if article == nil || !article.Enabled || !article.ExternalImport || article.TypechoID != original.ID ||
				!article.PublishedAt.Equal(original.PublishedAt) || publication.URL(article.ID) != original.URL || publicGet(reopened, original.URL).Code != 200 {
				t.Fatalf("lost identity after rename: %+v", article)
			}
			p = importPlanForTest(t, h, "", "")
			if p.Summary.Ready != 0 || p.Summary.Existing != 2 || p.Posts[0].Path != moved || p.Posts[0].URL != original.URL {
				t.Fatalf("duplicate import plan: %+v", p)
			}
			if again := importPlanForTest(t, h, "", p.Checksum); again.Summary.Imported != 0 {
				t.Fatalf("duplicate created: %+v", again)
			}
			if _, err := os.Stat(filepath.Join(dir, original.Path)); !os.IsNotExist(err) {
				t.Fatalf("original path recreated: %v", err)
			}
			if _, _, err := reopened.publications.SetWithChanges(reopened.vault, moved, false, nil, "", ""); err != nil {
				t.Fatal(err)
			}
			p = importPlanForTest(t, h, "", "")
			if p.Summary.Conflicts != 1 || p.Summary.Ready != 0 || p.Posts[0].URL != "" {
				t.Fatalf("withdrawn identity ignored: %+v", p)
			}
		})
	}
}

func TestTypechoPendingRenameRequiresRefresh(t *testing.T) {
	a, dir, _, _ := gitApp(t)
	old := publishForTest(t, a, "note.md", nil)
	h := testHandler(t, a)
	before := a.publications.Head()
	p := importPlanForTest(t, h, "", "")
	// Simulate a checkout that has advanced without its publication transaction.
	gitCmd(t, dir, "mv", "note.md", "renamed.md")
	gitCmd(t, dir, "commit", "-m", "Move existing post")
	gitCmd(t, dir, "push")
	if plan := importPlanForTest(t, h, "", ""); !strings.Contains(plan.Blocked, "重命名") {
		t.Fatalf("pending rename not detected: %+v", plan)
	}
	w := typechoRequest(t, h, typechoEndpoint+"/apply", sampleTypechoSQL, p.Checksum, "")
	if w.Code != 409 || a.publications.Head() != before {
		t.Fatalf("skipped pending move: %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(filepath.Join(dir, "typecho")); !os.IsNotExist(err) {
		t.Fatalf("files written before resolving move: %v", err)
	}
	if w = editRequest(h, "POST", "/admin/api/publications/refresh", nil); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	p = importPlanForTest(t, h, "", "")
	if result := importPlanForTest(t, h, "", p.Checksum); result.Summary.Imported != 2 {
		t.Fatal(result)
	}
	if moved := a.publications.Snapshot()["renamed.md"]; moved == nil || moved.ID != old.ID {
		t.Fatal("original article identity lost")
	}
}

func TestTypechoSiteBoundToReviewAndStoredIdentity(t *testing.T) {
	a, _, _ := publishFixture(t)
	h := testHandler(t, a)
	for _, sites := range [][]string{{"bad site"}, {strings.Repeat("a", 49)}, {"one", "two"}} {
		if w := typechoRequest(t, h, typechoEndpoint+"/preview", sampleTypechoSQL, "", "", sites...); w.Code != 400 {
			t.Fatalf("invalid site accepted: %v", sites)
		}
	}
	p := importPlanForTest(t, h, "", "")
	if w := typechoRequest(t, h, typechoEndpoint+"/apply", sampleTypechoSQL, p.Checksum, "", "other"); w.Code != 409 {
		t.Fatal("preview not bound to site")
	}
	one := importPlanForTest(t, h, "", p.Checksum)
	p = importPlanForTest(t, h, "other", "")
	if p.Summary.Ready != 2 || p.Posts[0].Path != "typecho/other-42.md" {
		t.Fatal(p)
	}
	two := importPlanForTest(t, h, "other", p.Checksum)
	if two.Summary.Imported != 2 || one.Posts[0].URL == two.Posts[0].URL {
		t.Fatal("distinct sites share an identity")
	}
	for site, first := range map[string]typechoImportPlan{"": one, "other": two} {
		if got := importPlanForTest(t, h, site, ""); got.Summary.Existing != 2 || got.Posts[0].URL != first.Posts[0].URL {
			t.Fatalf("site %q: %+v", site, got)
		}
	}
}
