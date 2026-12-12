package corpus

import (
	"database/sql"
	"fmt"
	"strings"
	"unicode"
)

// Strong's tags on translation words, and which of them to trust.
//
// The tagged editions (eBible.org USFM) are not equally careful. The KJV's
// tags are hand-checked; the WEB, ASV and Segond tags come from an automatic
// aligner that is right about most content words and wrong about many small
// ones ("the" tagged as ἐν "in", "and" as ποιέω "do"), and sometimes wrong
// about a content word too (the WEB's Genesis 1:1 tags "God" and "earth" as
// שָׁמַיִם "heavens"). A wrong link is worse than none, so a tag is shown only
// when it passes every check that applies:
//
//   - its Strong's number is one of the original words of that very verse
//     (verse_analysis), so it can always open a real word study;
//   - it is not the Greek article or the Hebrew object marker, which carry
//     no meaning a reader would look up;
//   - the tagged text is not only function words (the, and, le, et ...);
//   - in English, one of its words matches an English rendering of that
//     number: a BSB gloss for it anywhere, the start of its lexicon
//     definition, or a pairing common in the hand-checked KJV tags ("LORD"
//     for יְהוָה, which the glosses call "Yahweh"). The aligner's errors can
//     be systematic (the WEB tags "earth" as "heavens" 149 times), so how
//     often a translation repeats a pairing proves nothing about it;
//   - in French, where there are no glosses to compare, the pairing of that
//     word and that number is common across the whole translation, both
//     ways: at least 5 times, at least 30% of the word's tags in that
//     testament, and at least 5% of that number's tags. The second share
//     stops a frequent number the aligner scatters over unrelated words
//     ("contre", "soit" tagged יְהוָה) from passing on the first alone.
//
// The filter favours precision: some correct tags are dropped, and those
// words simply are not links.

// wordSeg is a run of verse text, with the Strong's number it is tagged with
// (raw from the source: possibly several, comma separated) or "".
type wordSeg struct {
	Text    string
	Strongs string
}

// unhelpfulStrongs are tags that are never worth a link.
var unhelpfulStrongs = map[string]bool{
	"G3588": true, // ὁ, the article
	"H0853": true, // אֵת, the object marker
}

var stopwords = map[string]map[string]bool{
	"en": setOf(`a an the and or nor but of to that which who whom whose what in on at by for from with into unto upon
		as is am are was were be been being art it its he him his she her they them their we us our you ye thee thou thy
		thine your i me my mine this these those so not no shall will would should may might can could do does did doth
		have has had hath there then than when also even`),
	"fr": setOf(`le la les l un une des du de d et ou ni en à au aux que qu qui dont ce c cet cette ces se s ne n pas
		il elle ils elles on je j tu nous vous me m te t moi toi lui leur leurs mon ma mes ton ta tes son sa ses
		notre nos votre vos est sont était étaient été être a ont avait avaient y car mais donc or sur dans par pour avec`),
}

func setOf(words string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(words) {
		set[w] = true
	}
	return set
}

// tagFilter decides, verse by verse, which tags of one translation to keep.
type tagFilter struct {
	lang string
	// verseStrongs: verse id -> the Strong's numbers of its original words.
	verseStrongs map[string]map[string]bool
	// glossStems: Strong's number -> stems of the English words BSB and the
	// lexicon use for it.
	glossStems map[string]map[string]bool
	// pairs and words count this translation's own tags, per testament, for
	// languages without glosses.
	pairs   map[string]int
	words   map[string]int
	strongs map[string]int
}

// corpusWords holds what every translation's filter shares: the original
// words of each verse and the English used for each Strong's number.
type corpusWords struct {
	verseStrongs map[string]map[string]bool
	glossStems   map[string]map[string]bool
}

func loadCorpusWords(db *sql.DB) (*corpusWords, error) {
	cw := &corpusWords{verseStrongs: map[string]map[string]bool{}, glossStems: map[string]map[string]bool{}}

	rows, err := db.Query(`SELECT verse_id, strongs_id, COALESCE(english_gloss, '') FROM verse_analysis WHERE strongs_id <> ''`)
	if err != nil {
		return nil, fmt.Errorf("read verse analysis: %w", err)
	}
	for rows.Next() {
		var verseID, strongs, gloss string
		if err := rows.Scan(&verseID, &strongs, &gloss); err != nil {
			rows.Close()
			return nil, err
		}
		strongs = normalizeStrongs(strongs)
		if cw.verseStrongs[verseID] == nil {
			cw.verseStrongs[verseID] = map[string]bool{}
		}
		cw.verseStrongs[verseID][strongs] = true
		cw.addGloss(strongs, gloss)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	rows, err = db.Query(`SELECT strongs_id, COALESCE(definition, '') FROM lexicon`)
	if err != nil {
		return nil, fmt.Errorf("read lexicon: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var strongs, definition string
		if err := rows.Scan(&strongs, &definition); err != nil {
			return nil, err
		}
		// Only the opening of a definition: it lists the senses ("1) heaven,
		// heavens, sky"); further in come examples, citations and other
		// words in passing.
		if r := []rune(definition); len(r) > 120 {
			definition = string(r[:120])
		}
		cw.addGloss(normalizeStrongs(strongs), definition)
	}
	return cw, rows.Err()
}

func (cw *corpusWords) addGloss(strongs, text string) {
	for _, w := range splitWords(text) {
		if stopwords["en"][w] {
			continue
		}
		if cw.glossStems[strongs] == nil {
			cw.glossStems[strongs] = map[string]bool{}
		}
		cw.glossStems[strongs][stem(w)] = true
	}
}

// learnRenderings adds the common pairings of a hand-checked English
// translation's tags to the glosses, so a word every careful translator uses
// for a number counts as a rendering of it even when no BSB gloss does.
func (cw *corpusWords) learnRenderings(verses []translationVerse) {
	f := newTagFilter(cw, "en", verses)
	for key := range f.pairs {
		word, strongs, _ := strings.Cut(key, "|")
		if f.common(word, strongs) {
			if cw.glossStems[strongs] == nil {
				cw.glossStems[strongs] = map[string]bool{}
			}
			cw.glossStems[strongs][stem(word)] = true
		}
	}
}

// common reports whether this translation pairs word with strongs often
// enough, from both sides, to trust it.
func (f *tagFilter) common(word, strongs string) bool {
	pair := f.pairs[word+"|"+strongs]
	return pair >= 5 &&
		pair*10 >= f.words[word+"|"+strongs[:1]]*3 &&
		pair*20 >= f.strongs[strongs]
}

// newTagFilter builds the filter for one translation from its verses' raw
// tags.
func newTagFilter(cw *corpusWords, lang string, verses []translationVerse) *tagFilter {
	f := &tagFilter{
		lang:         lang,
		verseStrongs: cw.verseStrongs,
		glossStems:   cw.glossStems,
		pairs:        map[string]int{},
		words:        map[string]int{},
		strongs:      map[string]int{},
	}
	for _, v := range verses {
		for _, seg := range v.Words {
			if seg.Strongs == "" {
				continue
			}
			key := f.lastContentWord(seg.Text)
			if key == "" {
				continue
			}
			for _, s := range strings.Split(seg.Strongs, ",") {
				s = normalizeStrongs(s)
				if s == "" {
					continue
				}
				f.words[key+"|"+s[:1]]++
				f.pairs[key+"|"+s]++
				f.strongs[s]++
			}
		}
	}
	return f
}

// keep returns the normalized Strong's number to link seg to, or "".
func (f *tagFilter) keep(verseID string, seg wordSeg) string {
	if seg.Strongs == "" {
		return ""
	}
	content := f.contentWords(seg.Text)
	if len(content) == 0 {
		return ""
	}
	inVerse := f.verseStrongs[verseID]

	for _, s := range strings.Split(seg.Strongs, ",") {
		s = normalizeStrongs(s)
		if s == "" || unhelpfulStrongs[s] || !inVerse[s] {
			continue
		}
		if f.lang == "en" {
			for _, w := range content {
				if f.glossStems[s][stem(w)] {
					return s
				}
			}
			continue
		}
		if f.common(content[len(content)-1], s) {
			return s
		}
	}
	return ""
}

func (f *tagFilter) contentWords(text string) []string {
	var out []string
	for _, w := range splitWords(text) {
		if !stopwords[f.lang][w] {
			out = append(out, w)
		}
	}
	return out
}

func (f *tagFilter) lastContentWord(text string) string {
	content := f.contentWords(text)
	if len(content) == 0 {
		return ""
	}
	return content[len(content)-1]
}

// filterWords returns the verse's segments with untrusted tags removed and
// trusted ones normalized, or nil when no tag survives.
func (f *tagFilter) filterWords(v translationVerse) []wordSeg {
	if len(v.Words) == 0 {
		return nil
	}
	out := make([]wordSeg, 0, len(v.Words))
	kept := 0
	for _, seg := range v.Words {
		s := f.keep(v.VerseID, seg)
		if s != "" {
			kept++
		}
		out = append(out, wordSeg{Text: seg.Text, Strongs: s})
	}
	if kept == 0 {
		return nil
	}
	return out
}

// splitWords lowercases text and splits it into words. Apostrophes split too,
// so "L’Éternel" gives "l" and "éternel".
func splitWords(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r)
	})
}

// stem strips common English endings so "abideth", "abiding" and "abide"
// meet, as do "remains" and "remain". It only needs to make a tagged word and
// a gloss for the same Strong's number agree; it is not a full stemmer.
func stem(w string) string {
	for _, suffix := range []string{"eth", "est", "ing", "ies", "ied", "ed", "es", "s"} {
		if strings.HasSuffix(w, suffix) && len(w)-len(suffix) >= 3 {
			w = strings.TrimSuffix(w, suffix)
			if suffix == "ies" || suffix == "ied" {
				w += "y"
			}
			break
		}
	}
	return strings.TrimSuffix(w, "e")
}
