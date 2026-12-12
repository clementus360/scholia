package storage

import (
	"path/filepath"
	"testing"
)

// translationFixture is a tiny corpus with John 3:16-17 in BSB and only 3:16
// in KJV.
func translationFixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bible.db")

	db, err := OpenBibleDBForSeed(path)
	if err != nil {
		t.Fatalf("OpenBibleDBForSeed: %v", err)
	}
	if err := CreateBibleTables(db); err != nil {
		t.Fatalf("CreateBibleTables: %v", err)
	}
	for _, stmt := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO verses VALUES (?, 'BSB', 'John', 3, ?, ?)`, []any{"JHN.3.16", 16, "For God so loved the world"}},
		{`INSERT INTO verses VALUES (?, 'BSB', 'John', 3, ?, ?)`, []any{"JHN.3.17", 17, "For God did not send His Son"}},
		{`INSERT INTO verses VALUES (?, 'BSB', 'John', 4, ?, ?)`, []any{"JHN.4.1", 1, "Now Jesus learned"}},
		{`INSERT INTO verse_texts VALUES ('KJV', ?, ?, ?)`, []any{"JHN.3.16", "For God so loved the world, that he gave", `[[4,7,"G2316"],[11,16,"G0025"]]`}},
		{`INSERT INTO translations VALUES ('KJV', 'King James Version', 'en', 'Public domain', 1)`, nil},
		{`INSERT INTO translations VALUES ('BSB', 'Berean Standard Bible', 'en', 'Public domain', 0)`, nil},
	} {
		if _, err := db.Exec(stmt.query, stmt.args...); err != nil {
			t.Fatalf("%s: %v", stmt.query, err)
		}
	}
	if err := FinalizeBibleDB(db); err != nil {
		t.Fatalf("FinalizeBibleDB: %v", err)
	}
	db.Close()
	return path
}

func TestTranslationsAndChapters(t *testing.T) {
	db, err := OpenBibleDB(translationFixture(t))
	if err != nil {
		t.Fatalf("OpenBibleDB: %v", err)
	}
	defer db.Close()

	translations, err := ListTranslations(db)
	if err != nil {
		t.Fatalf("ListTranslations: %v", err)
	}
	if len(translations) != 2 || translations[0].ID != "BSB" || translations[1].ID != "KJV" {
		t.Errorf("translations not in sort order: %+v", translations)
	}

	if ok, _ := TranslationExists(db, "KJV"); !ok {
		t.Error("KJV should exist")
	}
	if ok, _ := TranslationExists(db, "NIV"); ok {
		t.Error("NIV should not exist")
	}

	for _, book := range []string{"JHN", "john", "John", "jhn"} {
		chapter, err := GetChapter(db, book, 3)
		if err != nil {
			t.Fatalf("GetChapter(%q): %v", book, err)
		}
		if chapter == nil {
			t.Fatalf("GetChapter(%q) = nil", book)
		}
		if chapter.Book != "JHN" || chapter.Reference != "John 3" || chapter.ChapterCount != 4 || len(chapter.Verses) != 2 {
			t.Errorf("GetChapter(%q) = %+v", book, chapter)
		}
	}
	if chapter, _ := GetChapter(db, "JHN", 5); chapter != nil {
		t.Errorf("chapter past the end should be nil, got %+v", chapter)
	}
	if chapter, _ := GetChapter(db, "Nowhere", 1); chapter != nil {
		t.Errorf("unknown book should be nil, got %+v", chapter)
	}

	chapter, _ := GetChapter(db, "JHN", 3)
	same, err := ApplyTranslation(db, DefaultTranslation, chapter.Verses)
	if err != nil || len(same) != 2 || same[0].Translation != "BSB" {
		t.Errorf("BSB should be unchanged, got %+v, %v", same, err)
	}

	kjv, err := ApplyTranslation(db, "KJV", chapter.Verses)
	if err != nil {
		t.Fatalf("ApplyTranslation: %v", err)
	}
	if len(kjv) != 1 || kjv[0].ID != "JHN.3.16" || kjv[0].Translation != "KJV" ||
		kjv[0].Text != "For God so loved the world, that he gave" || kjv[0].Book != "John" {
		t.Errorf("KJV verses = %+v (the missing 3:17 should be left out)", kjv)
	}
	if want := []WordTag{{4, 7, "G2316"}, {11, 16, "G0025"}}; len(kjv) == 1 &&
		(len(kjv[0].Tags) != 2 || kjv[0].Tags[0] != want[0] || kjv[0].Tags[1] != want[1]) {
		t.Errorf("KJV tags = %+v, want %+v", kjv[0].Tags, want)
	}
	// The input must not be modified.
	if chapter.Verses[0].Translation != "BSB" {
		t.Error("ApplyTranslation modified its input")
	}
}

func TestDecodeWordTags(t *testing.T) {
	if got := decodeWordTags(`[[0,3,"H0430"]]`); len(got) != 1 || got[0] != (WordTag{0, 3, "H0430"}) {
		t.Errorf("got %+v", got)
	}
	for _, raw := range []string{"", "{", `[[0,"x","H1"]]`, `[["a"]]`} {
		if got := decodeWordTags(raw); got != nil {
			t.Errorf("decodeWordTags(%q) = %+v, want nil", raw, got)
		}
	}
}

func TestPqInt64Array(t *testing.T) {
	if got := pqInt64Array([]int64{3, 10, 42}); got != "{3,10,42}" {
		t.Errorf("got %q", got)
	}
	if got := pqInt64Array(nil); got != "{}" {
		t.Errorf("got %q", got)
	}
}

func TestDecodeTags(t *testing.T) {
	if got := decodeTags(`["grace","a,b"]`); len(got) != 2 || got[1] != "a,b" {
		t.Errorf("got %#v", got)
	}
	for _, raw := range []string{"", "[]", "null"} {
		if got := decodeTags(raw); got == nil || len(got) != 0 {
			t.Errorf("decodeTags(%q) = %#v, want empty non-nil", raw, got)
		}
	}
}
