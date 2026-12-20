package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"obblog/internal/config"
	"obblog/internal/publication"
	"obblog/internal/vault"
)

// Exercise the same HTTP handler on both sides of the lazy-slot change. Only
// the local playlist service runs outside this process; setup is not timed.
func BenchmarkWidgetArchive(b *testing.B) {
	root := b.TempDir()
	binary := filepath.Join(root, "playlist")
	if out, err := exec.Command("go", "build", "-o", binary, "../../examples/plugins/local-playlist").CombinedOutput(); err != nil {
		b.Fatalf("%v: %s", err, out)
	}
	for _, tc := range []struct {
		name                      string
		widgets                   int
		manyTags, plugins, unused bool
	}{
		{"none", 0, false, false, false}, {"four", 4, false, false, false}, {"eight", 8, false, false, false},
		{"many-tags", 8, true, false, false}, {"two-plugins", 4, false, true, false}, {"unused", 4, false, true, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			must := func(err error) {
				b.Helper()
				if err != nil {
					b.Fatal(err)
				}
			}
			dir, data := b.TempDir(), b.TempDir()
			a := newApp(&config.Config{}, data)
			b.Cleanup(func() { a.Close() })
			var err error
			a.publications, err = publication.Open(data, dir)
			must(err)
			a.vault, err = vault.Open(dir)
			must(err)
			must(os.Mkdir(filepath.Join(dir, "typecho"), 0700))
			var jobs []publication.ImportNote
			for i := int64(1); i <= 100; i++ {
				tags := []string{"one", "two"}
				if tc.manyTags {
					for j := range 12 {
						tags = append(tags, fmt.Sprintf("t%d-%d", i, j))
					}
				}
				path := publication.TypechoPath("", i)
				raw := []byte("---\ntags: [" + strings.Join(tags, ",") + "]\ncategories: [archive]\n---\n# Hello\n\nText")
				must(os.WriteFile(filepath.Join(dir, path), raw, 0600))
				jobs = append(jobs, publication.ImportNote{ID: i, Path: path, Revision: vault.Revision(raw), PublishedAt: time.Unix(i, 0)})
			}
			_, err = a.publications.ImportExternalNotes(a.vault, "", jobs, "")
			must(err)
			var calls atomic.Int64
			if tc.plugins {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					calls.Add(1)
					fmt.Fprint(w, `{"items":[{"title":"sample-card"}]}`)
				}))
				b.Cleanup(srv.Close)
				manifest, err := os.ReadFile("../../examples/plugins/local-playlist/plugin.json")
				must(err)
				for _, id := range []string{"plug0", "plug1"} {
					pkg := filepath.Join(data, "plugins", id)
					must(os.MkdirAll(pkg, 0700))
					must(os.WriteFile(filepath.Join(pkg, "plugin.json"), manifest, 0600))
					must(os.Link(binary, filepath.Join(pkg, "local-playlist")))
					rec, rev, err := a.publications.PluginRecord(id)
					must(err)
					rec.Enabled, rec.Authorized = true, true
					rec.Config["source"] = srv.URL
					_, err = a.publications.SetPluginRecord(id, rev, rec)
					must(err)
				}
			}
			h := a.Handler()
			cookie := testSession(a)
			admin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { r.AddCookie(cookie); h.ServeHTTP(w, r) })
			if tc.widgets > 0 {
				var list []publication.WidgetInstance
				for i := range tc.widgets {
					widget := publication.WidgetInstance{ID: fmt.Sprintf("w%d", i), Type: []string{"author", "tag-cloud", "categories", "author"}[i%4], Settings: map[string]any{}}
					if tc.plugins {
						widget.Type = fmt.Sprintf("plugin:plug%d:playlist.read", i%2)
					} else if widget.Type == "author" {
						widget.Settings["bio"] = "**Example** [[other]]"
					}
					list = append(list, widget)
				}
				area := "footer"
				if tc.unused {
					area = "post.after"
				}
				var state struct{ Revision string }
				must(json.Unmarshal(editRequest(admin, "GET", "/admin/api/widgets", nil).Body.Bytes(), &state))
				w := editRequest(admin, "PUT", "/admin/api/widgets", map[string]any{"theme": "default", "revision": state.Revision, "widgets": map[string]any{area: list}})
				if w.Code != 200 {
					b.Fatal(w.Body)
				}
			}
			run := func() {
				w := httptest.NewRecorder()
				h.ServeHTTP(w, httptest.NewRequest("GET", "/archives", nil))
				if w.Code != 200 || tc.plugins && !tc.unused && bytes.Count(w.Body.Bytes(), []byte("sample-card")) != tc.widgets {
					b.Fatal("archive or cards unavailable")
				}
			}
			run()
			calls.Store(0)
			b.ReportAllocs()
			for b.Loop() {
				run()
			}
			b.ReportMetric(float64(calls.Load())/float64(b.N), "RPC/op")
		})
	}
}
