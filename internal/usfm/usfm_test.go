package usfm

import (
	"strings"
	"testing"
)

func TestParseKeepsTaggedWordsAndDropsNotes(t *testing.T) {
	src := `\id JHN eBible test
\h John
\mt1 The Good News According to John
\c 15
\s1 The True Vine
\p
\v 5 \wj \+w I|strong="G1473"\+w* \+w am|strong="G1510"\+w* the vine.\f + \fr 15:5 \ft A note \+wh אֱלֹהִים\+wh*\f* \+w You|strong="G5210"\+w*
\q1 \+w remain|strong="G3306"\+w*\wj*
\v 6 ¶ \add And\add* the \nd Lord\nd* said.
`
	book, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	if book.Code != "JHN" || len(book.Chapters) != 1 || book.Chapters[0].Number != 15 {
		t.Fatalf("book = %+v", book)
	}
	verses := book.Chapters[0].Verses
	if len(verses) != 2 {
		t.Fatalf("got %d verses", len(verses))
	}

	if got, want := verses[0].Text(), "I am the vine. You remain"; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
	want := []Segment{
		{"I", "G1473"}, {" ", ""}, {"am", "G1510"}, {" the vine. ", ""}, {"You", "G5210"}, {" ", ""}, {"remain", "G3306"},
	}
	if len(verses[0].Segments) != len(want) {
		t.Fatalf("segments = %q", verses[0].Segments)
	}
	for i := range want {
		if verses[0].Segments[i] != want[i] {
			t.Errorf("segment %d = %+v, want %+v", i, verses[0].Segments[i], want[i])
		}
	}

	if got := verses[1].Text(); got != "And the Lord said." {
		t.Errorf("verse 6 = %q", got)
	}
	if verses[1].Tagged() {
		t.Error("verse 6 has no tags")
	}
}

func TestParseJoinsPsalmTitleOntoVerseOne(t *testing.T) {
	src := `\id PSA
\c 23
\d A Psalm by \w David|strong="H1732"\w*.
\q1
\v 1 \w Yahweh|strong="H3068"\w* is my shepherd.
\v 2 He makes me lie down.
\d BETH
\v 3 He restores my soul.
`
	book, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	v := book.Chapters[0].Verses[0]
	if got, want := v.Text(), "A Psalm by David. Yahweh is my shepherd."; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
	if !v.Tagged() {
		t.Error("title tag lost")
	}
	if got := book.Chapters[0].Verses[1].Text(); got != "He makes me lie down." {
		t.Errorf("a later \\d leaked into verse 2: %q", got)
	}
	if got := book.Chapters[0].Verses[2].Text(); got != "He restores my soul." {
		t.Errorf("a later \\d leaked into verse 3: %q", got)
	}
}

func TestParseSkipsCrossReferencesAndVerseBridges(t *testing.T) {
	src := `\id GEN
\c 1
\p
\v 1 Au \x a \xo 1.1 \xt Job 38:4.\x*\w commencement|strong="H7225"\w*, Dieu créa.
\v 2-3 Deux et trois.
`
	book, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	vs := book.Chapters[0].Verses
	if got := vs[0].Text(); got != "Au commencement, Dieu créa." {
		t.Errorf("verse 1 = %q", got)
	}
	if vs[1].Number != 2 || vs[1].Text() != "Deux et trois." {
		t.Errorf("bridge = %+v", vs[1])
	}
}

func TestParseRequiresID(t *testing.T) {
	if _, err := Parse(strings.NewReader(`\c 1 \v 1 text`)); err == nil {
		t.Fatal("expected an error without \\id")
	}
}
