package handlers

import (
	"slices"
	"strings"
	"testing"
)

func TestNormalizeTags(t *testing.T) {
	got, err := normalizeTags([]string{" Grace ", "grace", "", "  ", "FAITH", "faith ", "hope"})
	if err != nil {
		t.Fatalf("normalizeTags: %v", err)
	}
	if want := []string{"grace", "faith", "hope"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}

	if got, _ := normalizeTags(nil); got == nil || len(got) != 0 {
		t.Errorf("nil input should give an empty, non-nil slice, got %#v", got)
	}

	if _, err := normalizeTags([]string{strings.Repeat("a", 41)}); err == nil {
		t.Error("expected an error for a 41-character tag")
	}
	if _, err := normalizeTags([]string{strings.Repeat("é", 40)}); err != nil {
		t.Errorf("40 multi-byte characters should be allowed: %v", err)
	}

	many := make([]string, 0, 21)
	for i := range 21 {
		many = append(many, strings.Repeat("x", i+1))
	}
	if _, err := normalizeTags(many); err == nil {
		t.Error("expected an error for 21 tags")
	}
	// Duplicates do not count towards the limit.
	if _, err := normalizeTags(append(many[:20], "X")); err != nil {
		t.Errorf("20 distinct tags plus a duplicate should be allowed: %v", err)
	}
}

func TestNormalizeFolder(t *testing.T) {
	if got, err := normalizeFolder("  Sermons / 2026 "); err != nil || got != "Sermons / 2026" {
		t.Errorf("got %q, %v", got, err)
	}
	if got, err := normalizeFolder("   "); err != nil || got != "" {
		t.Errorf("blank folder should clear it, got %q, %v", got, err)
	}
	if _, err := normalizeFolder(strings.Repeat("f", 81)); err == nil {
		t.Error("expected an error for an 81-character folder")
	}
}

func TestMoveInputValidate(t *testing.T) {
	folder := func(s string) *string { return &s }

	ids, name, problem := moveInput{NoteIDs: []int64{3, 1, 3}, Folder: folder("  Sermons · John ")}.validate()
	if problem != "" || name != "Sermons · John" || len(ids) != 2 || ids[0] != 3 || ids[1] != 1 {
		t.Errorf("got %v %q %q", ids, name, problem)
	}
	if _, name, problem := (moveInput{NoteIDs: []int64{1}, Folder: folder("")}).validate(); problem != "" || name != "" {
		t.Errorf("empty folder should mean none: %q %q", name, problem)
	}

	tooMany := make([]int64, maxMovedNotes+1)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	for name, input := range map[string]moveInput{
		"no folder":   {NoteIDs: []int64{1}},
		"no ids":      {Folder: folder("A")},
		"bad id":      {NoteIDs: []int64{0}, Folder: folder("A")},
		"too many":    {NoteIDs: tooMany, Folder: folder("A")},
		"long folder": {NoteIDs: []int64{1}, Folder: folder(strings.Repeat("é", maxFolderLength+1))},
	} {
		if _, _, problem := input.validate(); problem == "" {
			t.Errorf("%s: expected a problem", name)
		}
	}
}
