package storage

import "testing"

func TestEventStartYear(t *testing.T) {
	for in, want := range map[string]int{"-1920": -1920, "0048-02-01": 48, "-0003": -3, "26": 26} {
		if got, ok := eventStartYear(in); !ok || got != want {
			t.Errorf("eventStartYear(%q) = %d, %v", in, got, ok)
		}
	}
	for _, bad := range []string{"", "x", "0000"} {
		if _, ok := eventStartYear(bad); ok {
			t.Errorf("eventStartYear(%q) should fail", bad)
		}
	}
}

func TestDurationDays(t *testing.T) {
	if !(durationDays("1D") < durationDays("2M") && durationDays("2M") < durationDays("3Y") && durationDays("3Y") < durationDays("??")) {
		t.Error("durations out of order")
	}
	if durationDays("40Y") <= maxDatingEventDays || durationDays("3Y") > maxDatingEventDays {
		t.Error("dating bound misplaced")
	}
}

func TestWithinWindow(t *testing.T) {
	year := func(v int) *int { return &v }
	cases := []struct {
		start, end *int
		want       bool
	}{
		{year(-559), year(-530), true}, // Cyrus beside Daniel 5 (539 BC)
		{year(-486), year(-465), true}, // Xerxes
		{year(-106), year(-48), false}, // Pompey
		{year(-200), nil, false},       // an event long after
		{nil, nil, true},               // undated: kept
	}
	for _, c := range cases {
		if got := withinWindow(c.start, c.end, -538, worldWindowYears); got != c.want {
			t.Errorf("withinWindow(%v, %v) = %v", c.start, c.end, got)
		}
	}
}

func TestStubTarget(t *testing.T) {
	cases := map[string]string{
		"Exalted father. (see ABRAHAM.)": "abraham",
		"See ELIAS.":                     "elias",
		"The wind coming from the east, a long article that happens to end with see also the north.": "",
		"Whose God is Jehovah.": "",
	}
	for in, want := range cases {
		if got := stubTarget(in); got != want {
			t.Errorf("stubTarget(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestKeepDictionaryTerm(t *testing.T) {
	excluded := map[string]bool{"abram": true}
	keep := func(key string, verses int, linked bool, used ...string) bool {
		return keepDictionaryTerm(&dictionaryCandidate{key: key, verseCount: verses, linksVerseEntity: linked}, excluded, used)
	}
	if !keep("census", 16, false) || !keep("shepherd", 62, false) || !keep("east wind", 0, false) {
		t.Error("specific terms should be kept")
	}
	if keep("hand", 887, false) || keep("lord", 6674, false) || keep("abram", 50, false) || keep("elijah", 90, true) {
		t.Error("everyday, common, named or linked terms should be left out")
	}
	if keep("east", 180, false, "east wind") {
		t.Error("a term inside a longer kept one should be left out")
	}
}
