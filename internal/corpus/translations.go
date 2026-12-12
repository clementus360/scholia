package corpus

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// translationSource is one Bible translation the corpus offers. BSB has no
// File: its text is the verses table itself, seeded by seedBible.
//
// Only public-domain texts belong here. The corpus ships inside the API image,
// so anything listed is redistributed. See "Data sources" in README.md for
// where each file came from.
//
// Realign is for translations that number verses differently from BSB (see
// alignBook). The English ones share BSB's versification and map verse for
// verse; turning it on for them would do harm, e.g. it would move the WEB's
// Romans 14:24-26 doxology into chapter 15.
type translationSource struct {
	ID, Name, Language, License, File string
	Realign                           bool
}

// translationSources is the canonical list, in the order clients show it.
var translationSources = []translationSource{
	{"BSB", "Berean Standard Bible", "en", "Public domain", "", false},
	{"KJV", "King James Version", "en", "Public domain", "KJV.json", false},
	{"WEB", "World English Bible", "en", "Public domain", "WEB.json", false},
	{"ASV", "American Standard Version (1901)", "en", "Public domain", "ASV.json", false},
	{"LSG", "Louis Segond (1910)", "fr", "Public domain", "LSG.json", true},
}

// translationVerse is one verse of a translation, already mapped onto the BSB
// verse-id vocabulary.
type translationVerse struct {
	VerseID string
	Text    string
}

var (
	markupTags   = regexp.MustCompile(`<[^>]*>`)
	markupCurlys = regexp.MustCompile(`\{[^}]*\}`)
)

// cleanVerseText strips the markup some source files carry (inline tags,
// {footnote} braces) and collapses whitespace. Brackets are left alone: in
// these texts they are part of the translation (supplied words, disputed
// passages), not markup.
func cleanVerseText(text string) string {
	text = markupTags.ReplaceAllString(text, "")
	text = markupCurlys.ReplaceAllString(text, "")
	return strings.Join(strings.Fields(text), " ")
}

// sourceChapter is one chapter of a translation file, verses in file order.
type sourceChapter struct {
	Chapter int
	Verses  []sourceVerse
}

type sourceVerse struct {
	Verse int
	Text  string
}

// parseTranslation reads a translation in the scrollmapper/bible_databases
// JSON shape (the same shape as data/BSB.json) and maps each verse onto a BSB
// verse id through the seed's own book-name normalization, so "I Samuel",
// "1 Samuel" and "1SA" all land on 1SA.
//
// Verses whose id is not in known are dropped and counted: verse_texts only
// ever offers alternative text for verses the rest of the corpus knows about.
// With realign, chapters whose verse count differs from BSB's are renumbered
// first (see alignBook); that needs known, so a nil known disables it.
func parseTranslation(r io.Reader, known map[string]struct{}, realign bool) ([]translationVerse, int, error) {
	var data BSBJson
	if err := json.NewDecoder(r).Decode(&data); err != nil {
		return nil, 0, fmt.Errorf("decode translation: %w", err)
	}

	var bsbChapters map[string]map[int][]string
	if realign && known != nil {
		bsbChapters = chapterIndex(known)
	}

	verses := make([]translationVerse, 0, 31_102)
	seen := map[string]struct{}{}
	dropped := 0
	keep := func(v translationVerse) {
		if known != nil {
			if _, ok := known[v.VerseID]; !ok {
				dropped++
				return
			}
		}
		if _, dup := seen[v.VerseID]; dup {
			dropped++
			return
		}
		seen[v.VerseID] = struct{}{}
		verses = append(verses, v)
	}

	for _, book := range data.Books {
		code := canonicalBookCode(book.Name)

		chapters := make([]sourceChapter, 0, len(book.Chapters))
		for _, chap := range book.Chapters {
			sc := sourceChapter{Chapter: chap.Chapter}
			for _, v := range chap.Verses {
				text := cleanVerseText(v.Text)
				if text == "" {
					dropped++
					continue
				}
				sc.Verses = append(sc.Verses, sourceVerse{Verse: v.Verse, Text: text})
			}
			chapters = append(chapters, sc)
		}

		if bsbChapters == nil {
			for _, ch := range chapters {
				for _, v := range ch.Verses {
					keep(translationVerse{fmt.Sprintf("%s.%d.%d", code, ch.Chapter, v.Verse), v.Text})
				}
			}
			continue
		}

		aligned, unaligned := alignBook(code, chapters, bsbChapters[code])
		dropped += unaligned
		for _, v := range aligned {
			keep(v)
		}
	}
	return verses, dropped, nil
}

// chapterIndex groups verse ids by book code and chapter, each chapter's ids
// in verse order.
func chapterIndex(known map[string]struct{}) map[string]map[int][]string {
	type ref struct {
		id             string
		chapter, verse int
	}
	byBook := map[string][]ref{}
	for id := range known {
		parts := strings.Split(id, ".")
		if len(parts) != 3 {
			continue
		}
		chapter, err1 := strconv.Atoi(parts[1])
		verse, err2 := strconv.Atoi(parts[2])
		if err1 != nil || err2 != nil {
			continue
		}
		byBook[parts[0]] = append(byBook[parts[0]], ref{id, chapter, verse})
	}

	index := map[string]map[int][]string{}
	for book, refs := range byBook {
		sort.Slice(refs, func(i, j int) bool {
			if refs[i].chapter != refs[j].chapter {
				return refs[i].chapter < refs[j].chapter
			}
			return refs[i].verse < refs[j].verse
		})
		chapters := map[int][]string{}
		for _, r := range refs {
			chapters[r.chapter] = append(chapters[r.chapter], r.id)
		}
		index[book] = chapters
	}
	return index
}

// maxRealignChapters bounds a run of renumbered chapters. The longest in the
// shipped texts is Job 38-41 in the Segond.
const maxRealignChapters = 5

// alignBook maps a translation that numbers verses differently from BSB onto
// BSB's ids, using only verse counts, never the text. bsb holds BSB's ids per
// chapter, in order.
//
//   - A chapter with as many verses as BSB's maps verse for verse.
//   - In Psalms, a chapter with one or two extra verses numbers the title as
//     verses (the Hebrew convention). The title is joined onto verse 1, which
//     is how English Bibles that print it inline read.
//   - A run of consecutive mismatched chapters whose totals agree has had
//     verses moved across a chapter boundary (Exodus 7:26-29 in the Segond is
//     Exodus 8:1-4 in English). It maps by position across the run.
//   - Anything else is a verse split or merged somewhere inside a chapter, and
//     counts alone cannot say where. That chapter is dropped rather than shown
//     with text under the wrong verse numbers; it reports how many verses that
//     discarded.
func alignBook(code string, chapters []sourceChapter, bsb map[int][]string) ([]translationVerse, int) {
	aligned := make([]translationVerse, 0)
	dropped := 0

	mismatched := func(ch sourceChapter) bool { return len(ch.Verses) != len(bsb[ch.Chapter]) }

	for i := 0; i < len(chapters); {
		ch := chapters[i]
		ids := bsb[ch.Chapter]

		if !mismatched(ch) || len(ids) == 0 {
			// Same count, or a chapter BSB lacks entirely (whose ids the
			// caller then drops as unknown).
			for _, v := range ch.Verses {
				aligned = append(aligned, translationVerse{fmt.Sprintf("%s.%d.%d", code, ch.Chapter, v.Verse), v.Text})
			}
			i++
			continue
		}

		if extra := len(ch.Verses) - len(ids); code == "PSA" && extra >= 1 && extra <= 2 {
			title := make([]string, 0, extra+1)
			for _, v := range ch.Verses[:extra+1] {
				title = append(title, v.Text)
			}
			aligned = append(aligned, translationVerse{ids[0], strings.Join(title, " ")})
			for k, v := range ch.Verses[extra+1:] {
				aligned = append(aligned, translationVerse{ids[k+1], v.Text})
			}
			i++
			continue
		}

		// Grow a run of consecutive mismatched chapters until the totals
		// agree.
		run, have, want := 0, 0, 0
		for j := i; j < len(chapters) && j < i+maxRealignChapters && mismatched(chapters[j]); j++ {
			have += len(chapters[j].Verses)
			want += len(bsb[chapters[j].Chapter])
			if have == want {
				run = j - i + 1
				break
			}
		}
		if run == 0 {
			dropped += len(ch.Verses)
			i++
			continue
		}

		targets := make([]string, 0, want)
		for _, c := range chapters[i : i+run] {
			targets = append(targets, bsb[c.Chapter]...)
		}
		k := 0
		for _, c := range chapters[i : i+run] {
			for _, v := range c.Verses {
				aligned = append(aligned, translationVerse{targets[k], v.Text})
				k++
			}
		}
		i += run
	}
	return aligned, dropped
}

// seedTranslations registers every translation and loads the text of each
// non-BSB one from dir. It must run after seedBible, since it keeps only the
// verse ids the verses table has.
//
// A translation whose file is missing is skipped, not registered: listing a
// translation that then returns no verses would be worse than not offering it.
func seedTranslations(db *sql.DB, dir string) {
	known := map[string]struct{}{}
	rows, err := db.Query(`SELECT id FROM verses`)
	if err != nil {
		log.Fatalf("Failed to read verse ids for translations: %v", err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			log.Fatalf("Failed to read verse ids for translations: %v", err)
		}
		known[id] = struct{}{}
	}
	rows.Close()

	batch, err := newBatcher(db)
	if err != nil {
		log.Fatalf("Failed to start translation batch: %v", err)
	}

	for order, src := range translationSources {
		if src.File != "" {
			f, err := os.Open(filepath.Join(dir, src.File))
			if err != nil {
				log.Printf("⚠️ Translation %s not seeded: %v", src.ID, err)
				continue
			}
			verses, dropped, err := parseTranslation(f, known, src.Realign)
			f.Close()
			if err != nil {
				log.Printf("⚠️ Translation %s not seeded: %v", src.ID, err)
				continue
			}
			for _, v := range verses {
				if _, err := batch.Tx().Exec(
					`INSERT OR REPLACE INTO verse_texts (translation, verse_id, text) VALUES (?, ?, ?)`,
					src.ID, v.VerseID, v.Text,
				); err != nil {
					log.Fatalf("Failed to insert %s %s: %v", src.ID, v.VerseID, err)
				}
				if err := batch.Step(); err != nil {
					log.Fatalf("Failed to commit translation batch: %v", err)
				}
			}
			fmt.Printf("✅ Translation %s seeded: %d verses, %d dropped (no matching BSB verse).\n", src.ID, len(verses), dropped)
		}

		if _, err := batch.Tx().Exec(
			`INSERT OR REPLACE INTO translations (id, name, language, license, sort_order) VALUES (?, ?, ?, ?, ?)`,
			src.ID, src.Name, src.Language, src.License, order,
		); err != nil {
			log.Fatalf("Failed to register translation %s: %v", src.ID, err)
		}
	}

	if err := batch.Done(); err != nil {
		log.Fatalf("Failed to finish translations: %v", err)
	}
}
