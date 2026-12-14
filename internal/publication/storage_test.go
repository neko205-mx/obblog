package publication

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestOpenRejectsInvalidStateWithoutWriting(t *testing.T) {
	const blog = `{"title":"Site","description":"","author":"","footer":"","theme":"auto","accent":"#406c50","publicTheme":"default","pages":[]}`
	const article = `{"id":"0123456789abcdef0123456789abcdef","path":"typecho/42.md","title":"Post","publishedAt":"2020-01-01T00:00:00Z","updatedAt":"2020-01-01T00:00:00Z","enabled":true,"revised":false,"words":1,"useFrontMatterDate":false,"externalImport":true,"typechoId":42,"source":"---\ntypecho_id: 42\n---\nPost","references":{},"assets":{}}`
	const current = `{"version":2,"articles":{"typecho/42.md":` + article + `},"blog":` + blog + `}`
	for _, tc := range []struct{ name, file, raw string }{
		{"publication version", publicationsFile, `{"version":1,"articles":{}}`},
		{"missing blog", publicationsFile, `{"version":2,"articles":{}}`},
		{"missing theme", publicationsFile, strings.Replace(current, `"theme":"auto",`, "", 1)},
		{"page dates", publicationsFile, strings.Replace(current, `"pages":[]`, `"pages":[{"slug":"about","title":"About","source":""}]`, 1)},
		{"word count", publicationsFile, strings.Replace(current, `"words":1,`, "", 1)},
		{"date policy", publicationsFile, strings.Replace(current, `"useFrontMatterDate":false,`, "", 1)},
		{"no identity inference", publicationsFile, strings.Replace(current, `"typechoId":42,`, "", 1)},
		{"trailing JSON", publicationsFile, current + `{}`},
		{"preference version", prefsFile, `{"version":1,"values":{}}`},
		{"unknown key", prefsFile, `{"version":2,"values":{"unknown":true}}`},
		{"null value", prefsFile, `{"version":2,"values":{"editor.confirmDiscard":null}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, notes, data := metadataFixture(t)
			if err := os.MkdirAll(s.dir, 0700); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(s.dir, tc.file)
			if err := os.WriteFile(file, []byte(tc.raw), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := Open(data, notes); !errors.Is(err, ErrInvalidStore) || !strings.Contains(err.Error(), tc.file) {
				t.Fatalf("invalid state was not identified: %v", err)
			}
			if raw, err := os.ReadFile(file); err != nil || string(raw) != tc.raw {
				t.Fatalf("original file changed: %v", err)
			}
		})
	}
}

func TestPreferenceWritesAreAtomicAndPersistent(t *testing.T) {
	s, _, notes, data := metadataFixture(t)
	values, err := s.SetPreferences(map[string]bool{"editor.confirmDiscard": false})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(values, func(p Preference) bool { return p.Key == "editor.confirmDiscard" && p.Default && !p.Value }) {
		t.Fatalf("preference not applied: %+v", values)
	}
	if _, err := s.SetPreferences(map[string]bool{"editor.confirmDiscard": true, "unknown": true}); err == nil || !slices.Equal(values, s.Preferences()) {
		t.Fatal("invalid batch changed preferences")
	}
	reopened, err := Open(data, notes)
	if err != nil || !slices.Equal(reopened.Preferences(), values) {
		t.Fatalf("preference not persisted: %v", err)
	}
}
