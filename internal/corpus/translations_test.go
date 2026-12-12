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
		{VerseID: "1SA.3.10", Text: "And the LORD came, and stood"},
		{VerseID: "REV.22.21", Text: "The grace of our Lord be with you."},
		{VerseID: "3JO.1.15", Text: "[Peace] be to thee."},
	}
	if len(verses) != len(want) {
		t.Fatalf("got %d verses %v, want %d", len(verses), verses, len(want))
	}
	for i := range want {
		if verses[i].VerseID != want[i].VerseID || verses[i].Text != want[i].Text || verses[i].Words != nil {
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

func TestParseTranslationKeepsWordsOnlyWhenTheyMatchTheText(t *testing.T) {
	input := `{"translation":"KJV","books":[{"name":"JHN","chapters":[{"chapter":15,"verses":[
		{"verse":5,"text":"I am the vine","words":[["I","G1473"],[" am ",""],["the vine","G0288"]]},
		{"verse":6,"text":"If a man <i>abide</i> not","words":[["If a man ",""],["abide","G3306"],[" not",""]]},
		{"verse":7,"text":"If ye abide","words":[["If ye ",""],["abideth","G3306"]]}
	]}]}]}`
	known := map[string]struct{}{"JHN.15.5": {}, "JHN.15.6": {}, "JHN.15.7": {}}
	verses, _, err := parseTranslation(strings.NewReader(input), known, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(verses) != 3 {
		t.Fatalf("got %d verses", len(verses))
	}
	if len(verses[0].Words) != 3 || verses[0].Words[2] != (wordSeg{"the vine", "G0288"}) {
		t.Errorf("verse 5 words = %+v", verses[0].Words)
	}
	// Cleaning removed markup the words still had; the text is now "If a man
	// abide not", which the words join to.
	if verses[1].Words == nil {
		t.Error("verse 6 lost its words")
	}
	// Words that do not join into the text are unusable as offsets.
	if verses[2].Words != nil {
		t.Errorf("verse 7 kept mismatched words %+v", verses[2].Words)
	}
}

func TestAlignBookCarriesWordsThroughPsalmTitles(t *testing.T) {
	bsb := map[int][]string{3: {"PSA.3.1", "PSA.3.2"}}
	got, _ := alignBook("PSA", []sourceChapter{{3, []sourceVerse{
		{1, "Psaume de David.", []wordSeg{{"Psaume", ""}, {" de ", ""}, {"David", "H1732"}, {".", ""}}},
		{2, "Éternel", []wordSeg{{"Éternel", "H3068"}}},
		{3, "deux", nil},
	}}}, bsb)
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	var joined strings.Builder
	for _, w := range got[0].Words {
		joined.WriteString(w.Text)
	}
	if got[0].Text != "Psaume de David. Éternel" || joined.String() != got[0].Text {
		t.Errorf("verse 1 = %q, words join to %q", got[0].Text, joined.String())
	}
	if got[1].Words != nil {
		t.Errorf("verse 2 has no source words, got %+v", got[1].Words)
	}
}

func TestEncodeTagsUsesUTF16OffsetsAndTrimsPunctuation(t *testing.T) {
	// "é" is one UTF-16 unit; "𝔸" is two.
	got, n := encodeTags([]wordSeg{
		{"L’", ""}, {"Éternel", "H3068"}, {" 𝔸 ", ""}, {"berger:", "H7462"},
	})
	if want := `[[2,9,"H3068"],[13,19,"H7462"]]`; got != want || n != 2 {
		t.Errorf("encodeTags = %s (%d), want %s", got, n, want)
	}
}

func TestTagFilter(t *testing.T) {
	cw := &corpusWords{
		verseStrongs: map[string]map[string]bool{
			"JHN.15.5": {"G1473": true, "G3306": true, "G3588": true, "G0288": true},
		},
		glossStems: map[string]map[string]bool{},
	}
	cw.addGloss("G3306", "remains")
	cw.addGloss("G0288", "vine")
	cw.addGloss("G1473", "I")

	verse := func(words ...wordSeg) translationVerse {
		return translationVerse{VerseID: "JHN.15.5", Words: words}
	}

	t.Run("english", func(t *testing.T) {
		f := newTagFilter(cw, "en", nil)
		cases := []struct {
			seg  wordSeg
			want string
		}{
			{wordSeg{"abideth", "G3306"}, ""},           // no gloss here says "abide"
			{wordSeg{"remaineth", "G3306"}, "G3306"},    // gloss stem match
			{wordSeg{"the vine", "G288"}, "G0288"},      // normalized, article skipped
			{wordSeg{"the", "G1722"}, ""},               // function word
			{wordSeg{"He", "G3588"}, ""},                // the article is never linked
			{wordSeg{"fruit", "G2590"}, ""},             // not in this verse
			{wordSeg{"branches", "G3306"}, ""},          // in the verse, wrong word
			{wordSeg{"I", "G1473"}, ""},                 // pronouns are function words
			{wordSeg{"remain", "G9999,G3306"}, "G3306"}, // several numbers: first that passes
		}
		for _, c := range cases {
			if got := f.keep("JHN.15.5", c.seg); got != c.want {
				t.Errorf("keep(%+v) = %q, want %q", c.seg, got, c.want)
			}
		}
		if f.filterWords(verse(wordSeg{"the", "G1722"})) != nil {
			t.Error("a verse with no trusted tag should store none")
		}
	})

	t.Run("english learns renderings from the hand-checked translation", func(t *testing.T) {
		var kjv []translationVerse
		for range 5 {
			kjv = append(kjv, verse(wordSeg{"abideth", "G3306"}))
		}
		learned := &corpusWords{verseStrongs: cw.verseStrongs, glossStems: map[string]map[string]bool{}}
		learned.learnRenderings(kjv)
		f := newTagFilter(learned, "en", nil)
		if got := f.keep("JHN.15.5", wordSeg{"abides", "G3306"}); got != "G3306" {
			t.Errorf("abides = %q", got)
		}
		// A machine aligner repeating its own error does not make it right.
		var web []translationVerse
		for range 50 {
			web = append(web, verse(wordSeg{"branches", "G3306"}))
		}
		if got := newTagFilter(cw, "en", web).keep("JHN.15.5", wordSeg{"branches", "G3306"}); got != "" {
			t.Errorf("branches = %q", got)
		}
	})

	t.Run("french uses how often a pairing recurs", func(t *testing.T) {
		var verses []translationVerse
		for range 6 {
			verses = append(verses, verse(wordSeg{"demeure", "G3306"}))
		}
		verses = append(verses, verse(wordSeg{"sarments", "G3306"})) // a one-off
		f := newTagFilter(cw, "fr", verses)
		if got := f.keep("JHN.15.5", wordSeg{"demeure", "G3306"}); got != "G3306" {
			t.Errorf("demeure = %q", got)
		}
		if got := f.keep("JHN.15.5", wordSeg{"sarments", "G3306"}); got != "" {
			t.Errorf("sarments = %q", got)
		}
		if got := f.keep("JHN.15.5", wordSeg{"et", "G3306"}); got != "" {
			t.Errorf("et = %q", got)
		}

		// "contre" usually carries G3306 here, but G3306 is rendered
		// "demeure" far more often: 6 of 206 is under 5% of its tags.
		var scattered []translationVerse
		for range 200 {
			scattered = append(scattered, verse(wordSeg{"demeure", "G3306"}))
		}
		for range 6 {
			scattered = append(scattered, verse(wordSeg{"contre", "G3306"}))
		}
		g := newTagFilter(cw, "fr", scattered)
		if got := g.keep("JHN.15.5", wordSeg{"contre", "G3306"}); got != "" {
			t.Errorf("contre = %q", got)
		}
	})
}
