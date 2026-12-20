package publication

import (
	"errors"
	"strings"
	"testing"
	"time"

	"obblog/internal/vault"
)

func TestTypechoIdentitySurvivesMoveAndWithdrawal(t *testing.T) {
	s, v, notes, data := metadataFixture(t)
	if err := v.CheckTypechoDirectory(true); err != nil {
		t.Fatal(err)
	}
	const source = "---\ntitle: 从旧站迁移\ntypecho_id: 42\n---\n\n原文"
	date := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	path := TypechoPath("", 42)
	writeMetadataNote(t, notes, path, source)
	job := ImportNote{ID: 42, Path: path, Revision: vault.Revision([]byte(source)), PublishedAt: date}
	head := strings.Repeat("a", 40)
	created, err := s.ImportExternalNotes(v, "", []ImportNote{job}, head)
	if err != nil || s.Head() != head {
		t.Fatalf("import failed: %v", err)
	}

	// Moving the post or changing its YAML does not change its source identity.
	const moved = "renamed.md"
	writeMetadataNote(t, notes, moved, "---\ntypecho_id: 100\n---\n\n更新")
	if _, err := s.RefreshWithChanges(v, map[string]string{path: moved}, strings.Repeat("b", 40), nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SetWithChanges(v, moved, false, nil, "", ""); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(data, notes)
	if err != nil {
		t.Fatal(err)
	}
	got := reopened.Snapshot()[moved]
	if got == nil || got.Enabled || got.ID != created[0].ID || got.TypechoID != 42 || !got.PublishedAt.Equal(date) || got.Source == source {
		t.Fatalf("identity lost: %+v", got)
	}
	if _, err := reopened.ImportExternalNotes(v, "", []ImportNote{job}, head); !errors.Is(err, vault.ErrConflict) || len(reopened.Snapshot()) != 1 {
		t.Fatalf("duplicate identity accepted: %v", err)
	}

	job.Path = TypechoPath("other", job.ID)
	writeMetadataNote(t, notes, job.Path, source)
	if _, err := reopened.ImportExternalNotes(v, "other", []ImportNote{job}, head); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(data, notes); err != nil {
		t.Fatalf("unrelated namespace blocked: %v", err)
	}
}
