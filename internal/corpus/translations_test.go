package corpus

import (
	"fmt"
	"strings"
	"testing"
)

func TestParseTranslationMapsBooksOntoBSBIds(t *testing.T) {
	// The scrollmapper files spell books the KJV way: Roman numerals and
	// "Revelation of John". They must land on the same ids seedBible writes.
	input := `{"translation":"KJV: test","books":[
		{"name":"I Samuel","chapters":[{"chapter":3,"verses":[{"verse":10,"text":"  And the LORD came,\n and stood  "}]}]},
		{"name":"Revelation of John","chapters":[{"chapter":22,"verses":[
			{"verse":21,"text":"The grace <i>of</i> our Lord{note} be with you."},
			{"verse":22,"text":"not in BSB"}]}]},
		{"name":"Song of Solomon","chapters":[{"chapter":1,"verses":[{"verse":1,"text":"   "}]}]},
		{"name":"III John","chapters":[{"chapter":1,"verses":[{"verse":15,"text":"[Peace] be to thee."}]}]}
	]}`
	known := map[string]struct{}{
		"1SA.3.10": {}, "REV.22.21": {}, "SNG.1.1": {}, "3JO.1.15": {},
	}

	verses, dropped, err := parseTranslation(strings.NewReader(input), known, false)
	if err != nil {
		t.Fatalf("parseTranslation: %v", err)
	}

	want := []translationVerse{
		{"1SA.3.10", "And the LORD came, and stood"},
		{"REV.22.21", "The grace of our Lord be with you."},
		{"3JO.1.15", "[Peace] be to thee."},
	}
	if len(verses) != len(want) {
		t.Fatalf("got %d verses %v, want %d", len(verses), verses, len(want))
	}
	for i := range want {
		if verses[i] != want[i] {
			t.Errorf("verse %d = %+v, want %+v", i, verses[i], want[i])
		}
	}
	// REV.22.22 has no BSB verse; SNG.1.1 is empty after cleaning.
	if dropped != 2 {
		t.Errorf("dropped = %d, want 2", dropped)
	}
}

func TestParseTranslationRejectsInvalidJSON(t *testing.T) {
	if _, _, err := parseTranslation(strings.NewReader("{"), nil, false); err == nil {
		t.Fatal("expected an error for truncated JSON")
	}
}

// Every book name used by the shipped translation files must resolve to a
// known code, or its verses would be silently dropped as "not in BSB".
func TestTranslationBookNamesResolve(t *testing.T) {
	names := []string{
		"I Samuel", "II Samuel", "I Kings", "II Kings", "I Chronicles", "II Chronicles",
		"Song of Solomon", "I Corinthians", "II Corinthians", "I Thessalonians",
		"II Thessalonians", "I Timothy", "II Timothy", "I Peter", "II Peter",
		"I John", "II John", "III John", "Revelation of John", "Psalms", "Philemon",
	}
	for _, name := range names {
		code := canonicalBookCode(name)
		if _, ok := bookCodeToName[code]; !ok {
			t.Errorf("%q resolved to unknown code %q", name, code)
		}
	}
}

func TestAlignBook(t *testing.T) {
	verses := func(texts ...string) []sourceVerse {
		out := make([]sourceVerse, len(texts))
		for i, text := range texts {
			out[i] = sourceVerse{Verse: i + 1, Text: text}
		}
		return out
	}
	ids := func(book string, chapter, n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("%s.%d.%d", book, chapter, i+1)
		}
		return out
	}
	check := func(t *testing.T, got []translationVerse, want map[string]string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("got %d verses %v, want %d", len(got), got, len(want))
		}
		for _, v := range got {
			if want[v.VerseID] != v.Text {
				t.Errorf("%s = %q, want %q", v.VerseID, v.Text, want[v.VerseID])
			}
		}
	}

	t.Run("verses moved across a chapter boundary", func(t *testing.T) {
		// Like Exodus 7-8: the translation ends chapter 1 two verses later.
		bsb := map[int][]string{1: ids("EXO", 1, 2), 2: ids("EXO", 2, 3), 3: ids("EXO", 3, 1)}
		got, dropped := alignBook("EXO", []sourceChapter{
			{1, verses("a", "b", "c", "d")},
			{2, verses("e")},
			{3, verses("f")},
		}, bsb)
		check(t, got, map[string]string{
			"EXO.1.1": "a", "EXO.1.2": "b", "EXO.2.1": "c", "EXO.2.2": "d", "EXO.2.3": "e", "EXO.3.1": "f",
		})
		if dropped != 0 {
			t.Errorf("dropped = %d", dropped)
		}
	})

	t.Run("psalm titles numbered as verses", func(t *testing.T) {
		bsb := map[int][]string{3: ids("PSA", 3, 2), 51: ids("PSA", 51, 2)}
		got, _ := alignBook("PSA", []sourceChapter{
			{3, verses("Title.", "one", "two")},
			{51, verses("Title,", "occasion.", "one", "two")},
		}, bsb)
		check(t, got, map[string]string{
			"PSA.3.1": "Title. one", "PSA.3.2": "two",
			"PSA.51.1": "Title, occasion. one", "PSA.51.2": "two",
		})
	})

	t.Run("a split inside one chapter is dropped, not guessed", func(t *testing.T) {
		bsb := map[int][]string{1: ids("MRK", 1, 2), 2: ids("MRK", 2, 2)}
		got, dropped := alignBook("MRK", []sourceChapter{
			{1, verses("a", "b", "c")},
			{2, verses("d", "e")},
		}, bsb)
		check(t, got, map[string]string{"MRK.2.1": "d", "MRK.2.2": "e"})
		if dropped != 3 {
			t.Errorf("dropped = %d, want 3", dropped)
		}
	})

	t.Run("a balanced pair separated by a matching chapter is not merged", func(t *testing.T) {
		// +1 in chapter 1, -1 in chapter 3: unrelated, so both are dropped and
		// chapter 2 keeps its own numbering.
		bsb := map[int][]string{1: ids("1SA", 1, 1), 2: ids("1SA", 2, 1), 3: ids("1SA", 3, 2)}
		got, dropped := alignBook("1SA", []sourceChapter{
			{1, verses("a", "b")},
			{2, verses("c")},
			{3, verses("d")},
		}, bsb)
		check(t, got, map[string]string{"1SA.2.1": "c"})
		if dropped != 3 {
			t.Errorf("dropped = %d, want 3", dropped)
		}
	})
}
