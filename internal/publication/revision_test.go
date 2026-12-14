package publication

import (
	"errors"
	"testing"

	"obblog/internal/vault"
)

func TestPublishChecksTheCopiedRevision(t *testing.T) {
	s, v, dir, _ := metadataFixture(t)
	const name = "draft.md"
	const reviewed = "# Reviewed\r\n"
	rev := vault.Revision([]byte(reviewed))
	writeMetadataNote(t, dir, name, "# Not reviewed")
	for _, stale := range []string{"", rev} {
		if _, err := s.Set(v, name, true, nil, "", stale); !errors.Is(err, vault.ErrConflict) || len(s.Snapshot()) != 0 {
			t.Fatalf("first publish accepted unreviewed text: %v", err)
		}
	}
	writeMetadataNote(t, dir, name, reviewed)
	article, err := s.Set(v, name, true, nil, "", rev)
	if err != nil || article.Source != reviewed {
		t.Fatalf("publish: %+v %v", article, err)
	}
	writeMetadataNote(t, dir, name, "# External edit")
	if err := s.Refresh(v, nil, "", &vault.SavedNote{Path: name, Revision: rev}); !errors.Is(err, vault.ErrConflict) || s.Snapshot()[name] != article {
		t.Fatalf("save refresh accepted an intervening edit: %v", err)
	}
	if _, err := s.Set(v, name, false, nil, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Set(v, name, true, nil, "", rev); !errors.Is(err, vault.ErrConflict) || s.Snapshot()[name].Enabled {
		t.Fatalf("republished a stale revision: %v", err)
	}
}
