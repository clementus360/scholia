package storage

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

// DefaultTranslation is the translation in the verses table. Every verse id,
// and every feature keyed on one, comes from it.
const DefaultTranslation = "BSB"

type Translation struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Language string `json:"language"`
	License  string `json:"license"`
}

// ChapterResult is one whole chapter of a book.
type ChapterResult struct {
	Reference    string  `json:"reference"`
	Book         string  `json:"book"`
	Chapter      int     `json:"chapter"`
	Verses       []Verse `json:"verses"`
	ChapterCount int     `json:"-"`
}

// NormalizeTranslationID upper-cases a translation id from a query string. ""
// means the default.
func NormalizeTranslationID(id string) string {
	id = strings.ToUpper(strings.TrimSpace(id))
	if id == "" {
		return DefaultTranslation
	}
	return id
}

func ListTranslations(db *sql.DB) ([]Translation, error) {
	rows, err := db.Query(`
		SELECT id, coalesce(name, ''), coalesce(language, ''), coalesce(license, '')
		FROM translations
		ORDER BY sort_order ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	translations := make([]Translation, 0)
	for rows.Next() {
		var t Translation
		if err := rows.Scan(&t.ID, &t.Name, &t.Language, &t.License); err != nil {
			return nil, err
		}
		translations = append(translations, t)
	}
	return translations, rows.Err()
}

// TranslationExists reports whether id is a registered translation.
func TranslationExists(db *sql.DB, id string) (bool, error) {
	var found int
	err := db.QueryRow(`SELECT 1 FROM translations WHERE id = ?`, id).Scan(&found)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// ApplyTranslation returns verses with their text replaced by translation's,
// and Translation set to its id. Verses the translation does not have are
// left out. The BSB verses are the input because they carry the ids, book
// names and order every caller already resolved; this only swaps the text.
//
// For DefaultTranslation it returns verses unchanged.
func ApplyTranslation(db *sql.DB, translation string, verses []Verse) ([]Verse, error) {
	if translation == DefaultTranslation || len(verses) == 0 {
		return verses, nil
	}

	// One query for the whole passage. A range never leaves one book, and the
	// longest (Psalms, 2,461 verses) is well under SQLite's limit of 32,766
	// bound parameters.
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(verses)), ",")
	args := make([]any, 0, len(verses)+1)
	args = append(args, translation)
	for _, v := range verses {
		args = append(args, v.ID)
	}

	rows, err := db.Query(`
		SELECT verse_id, text, tags FROM verse_texts
		WHERE translation = ? AND verse_id IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type stored struct {
		text string
		tags []WordTag
	}
	texts := make(map[string]stored, len(verses))
	for rows.Next() {
		var id, text string
		var tags sql.NullString
		if err := rows.Scan(&id, &text, &tags); err != nil {
			return nil, err
		}
		texts[id] = stored{text: text, tags: decodeWordTags(tags.String)}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	result := make([]Verse, 0, len(verses))
	for _, v := range verses {
		found, ok := texts[v.ID]
		if !ok {
			continue
		}
		v.Text = found.text
		v.Tags = found.tags
		v.Translation = translation
		result = append(result, v)
	}
	return result, nil
}

// GetChapter returns every verse of one chapter, in BSB, or nil when the book
// or chapter does not exist. book may be any spelling the verse references
// accept: an OSIS/USFM code ("JHN", "1JN") or a name ("john", "Song of Songs").
func GetChapter(db *sql.DB, book string, chapter int) (*ChapterResult, error) {
	bookName := resolveBookName(book)
	if bookName == "" || chapter <= 0 {
		return nil, nil
	}

	var chapterCount sql.NullInt64
	if err := db.QueryRow(`SELECT MAX(chapter) FROM verses WHERE book = ?`, bookName).Scan(&chapterCount); err != nil {
		return nil, err
	}
	if !chapterCount.Valid || chapter > int(chapterCount.Int64) {
		return nil, nil
	}

	rows, err := db.Query(`
		SELECT id, translation, book, chapter, verse, text
		FROM verses
		WHERE book = ? AND chapter = ?
		ORDER BY verse ASC`, bookName, chapter)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	verses := make([]Verse, 0)
	for rows.Next() {
		var v Verse
		if err := rows.Scan(&v.ID, &v.Translation, &v.Book, &v.Chapter, &v.Verse, &v.Text); err != nil {
			return nil, err
		}
		verses = append(verses, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(verses) == 0 {
		return nil, nil
	}

	// The book code is the prefix of the verse ids, which is the corpus's own
	// spelling even when the request used an alias like 1JN.
	code, _, _ := strings.Cut(verses[0].ID, ".")

	return &ChapterResult{
		Reference:    fmt.Sprintf("%s %d", bookName, chapter),
		Book:         code,
		Chapter:      chapter,
		Verses:       verses,
		ChapterCount: int(chapterCount.Int64),
	}, nil
}

// decodeWordTags reads the stored [[start, end, "G3306"], ...] form. Anything
// malformed yields no tags rather than an error: the text is still worth
// serving without its links.
func decodeWordTags(raw string) []WordTag {
	if raw == "" {
		return nil
	}
	var rows [][3]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		return nil
	}
	tags := make([]WordTag, 0, len(rows))
	for _, row := range rows {
		var tag WordTag
		if json.Unmarshal(row[0], &tag.Start) != nil ||
			json.Unmarshal(row[1], &tag.End) != nil ||
			json.Unmarshal(row[2], &tag.Strongs) != nil {
			return nil
		}
		tags = append(tags, tag)
	}
	return tags
}
