package handlers

import (
	"database/sql"
	"fmt"
	"net/http"
	"strconv"

	"github.com/clementus360/scholia/internal/auth"
	httputil "github.com/clementus360/scholia/internal/http"
	"github.com/clementus360/scholia/internal/storage"
	"github.com/go-chi/chi/v5"
)

// VerseHandler serves verse detail. Almost everything it reads comes from the
// Bible corpus, but the "notes on this verse" section reaches into Postgres, so
// it holds both handles.
type VerseHandler struct {
	bible *sql.DB
	users *sql.DB
}

func NewVerseHandler(stores *storage.Stores) *VerseHandler {
	return &VerseHandler{bible: stores.Bible, users: stores.Users}
}

type VerseRangeResponse struct {
	Reference string          `json:"reference"`
	Start     string          `json:"start"`
	End       string          `json:"end"`
	Verses    []storage.Verse `json:"verses"`
}

// translationParam reads ?translation= and checks it is a registered one. It
// writes the error response itself and reports whether the caller should
// continue. Omitted means BSB.
func (h *VerseHandler) translationParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	translation := storage.NormalizeTranslationID(r.URL.Query().Get("translation"))
	if translation == storage.DefaultTranslation {
		return translation, true
	}

	exists, err := storage.TranslationExists(h.bible, translation)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return "", false
	}
	if !exists {
		httputil.Error(w, "Unknown translation", http.StatusBadRequest)
		return "", false
	}
	return translation, true
}

// GetVerse handles GET /api/v1/verse/{osis_id}?translation=
//
// References always resolve against BSB, whose ids everything is keyed on;
// another translation only replaces the text. A verse that translation lacks is
// left out of a range, and a single one is a 404.
func (h *VerseHandler) GetVerse(w http.ResponseWriter, r *http.Request) {
	translation, ok := h.translationParam(w, r)
	if !ok {
		return
	}

	reference := chi.URLParam(r, "osis_id")
	result, err := storage.GetVerseRangeByReference(h.bible, reference)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}

	if result == nil {
		httputil.Error(w, "Verse not found", http.StatusNotFound)
		return
	}

	single := len(result.Verses) == 1 && result.Start == result.End

	verses, err := storage.ApplyTranslation(h.bible, translation, result.Verses)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}

	if single {
		if len(verses) == 0 {
			httputil.Error(w, "Verse not found in this translation", http.StatusNotFound)
			return
		}
		httputil.Success(w, verses[0], http.StatusOK)
		return
	}

	httputil.Success(w, VerseRangeResponse{
		Reference: result.Reference,
		Start:     result.Start,
		End:       result.End,
		Verses:    verses,
	}, http.StatusOK, map[string]any{"count": len(verses)})
}

// GetChapter handles GET /api/v1/chapter/{book}/{chapter}?translation=
//
// /verse/{osis_id} cannot express a whole chapter without already knowing its
// last verse, so reading views use this instead.
func (h *VerseHandler) GetChapter(w http.ResponseWriter, r *http.Request) {
	translation, ok := h.translationParam(w, r)
	if !ok {
		return
	}

	chapterNum, err := strconv.Atoi(chi.URLParam(r, "chapter"))
	if err != nil || chapterNum <= 0 {
		httputil.Error(w, "Invalid chapter", http.StatusBadRequest)
		return
	}

	chapter, err := storage.GetChapter(h.bible, chi.URLParam(r, "book"), chapterNum)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	if chapter == nil {
		httputil.Error(w, "Chapter not found", http.StatusNotFound)
		return
	}

	chapter.Verses, err = storage.ApplyTranslation(h.bible, translation, chapter.Verses)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}

	httputil.Success(w, chapter, http.StatusOK, map[string]any{"chapter_count": chapter.ChapterCount})
}

// GetTranslations handles GET /api/v1/translations
func (h *VerseHandler) GetTranslations(w http.ResponseWriter, r *http.Request) {
	translations, err := storage.ListTranslations(h.bible)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	httputil.Success(w, translations, http.StatusOK)
}

type VerseContextResponse struct {
	Verse     *storage.Verse               `json:"verse"`
	Analysis  []storage.VerseAnalysisToken `json:"analysis"`
	Lexicon   []storage.LexiconEntry       `json:"lexicon"`
	Locations []storage.Location           `json:"locations"`
	// Places named elsewhere in the chapter, for the map; see
	// storage.GetChapterLocations.
	ChapterLocations []storage.NearbyLocation    `json:"chapter_locations"`
	People           []storage.Person            `json:"people"`
	Groups           []storage.Group             `json:"groups"`
	Events           []storage.Event             `json:"events"`
	Setting          *storage.VerseSetting       `json:"setting,omitempty"`
	World            *storage.WorldContext       `json:"world,omitempty"`
	Articles         []storage.DictionaryArticle `json:"articles"`
	External         []storage.ExternalArticle   `json:"external"`
	Suggestions      []storage.EntitySuggestion  `json:"suggestions"`
	CrossReferences  []string                    `json:"cross_references"`
	Notes            []storage.Note              `json:"notes"`
}

type VerseRangeContextResponse struct {
	Reference       string                                  `json:"reference"`
	Start           string                                  `json:"start"`
	End             string                                  `json:"end"`
	Verse           *storage.Verse                          `json:"verse,omitempty"`
	Verses          []storage.Verse                         `json:"verses"`
	Analysis        []storage.VerseAnalysisToken            `json:"analysis"`
	AnalysisByVerse map[string][]storage.VerseAnalysisToken `json:"analysis_by_verse"`
	Lexicon         []storage.LexiconEntry                  `json:"lexicon"`
	Locations       []storage.Location                      `json:"locations"`
	People          []storage.Person                        `json:"people"`
	Groups          []storage.Group                         `json:"groups"`
	Events          []storage.Event                         `json:"events"`
	Setting         *storage.VerseSetting                   `json:"setting,omitempty"`
	World           *storage.WorldContext                   `json:"world,omitempty"`
	Articles        []storage.DictionaryArticle             `json:"articles"`
	External        []storage.ExternalArticle               `json:"external"`
	Suggestions     []storage.EntitySuggestion              `json:"suggestions"`
	CrossReferences []string                                `json:"cross_references"`
	Notes           []storage.Note                          `json:"notes"`
}

type VerseRangeCrossRefsResponse struct {
	Reference       string   `json:"reference"`
	Start           string   `json:"start"`
	End             string   `json:"end"`
	VerseID         string   `json:"verse_id,omitempty"`
	CrossReferences []string `json:"cross_references"`
}

type VerseRangeAnalysisResponse struct {
	Reference       string                                  `json:"reference"`
	Start           string                                  `json:"start"`
	End             string                                  `json:"end"`
	Verse           *storage.Verse                          `json:"verse,omitempty"`
	Verses          []storage.Verse                         `json:"verses"`
	Analysis        []storage.VerseAnalysisToken            `json:"analysis"`
	AnalysisByVerse map[string][]storage.VerseAnalysisToken `json:"analysis_by_verse"`
}

// GetVerseContext handles GET /api/v1/verse/{osis_id}/context
func (h *VerseHandler) GetVerseContext(w http.ResponseWriter, r *http.Request) {
	reference := chi.URLParam(r, "osis_id")
	principal, _ := auth.PrincipalFromContext(r.Context())
	ownerID := principal.UserID
	pagination, err := httputil.ParsePagination(r, 100, 500)
	if err != nil {
		httputil.Error(w, "Invalid pagination parameters", http.StatusBadRequest)
		return
	}

	rangeResult, err := storage.GetVerseRangeByReference(h.bible, reference)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	if rangeResult == nil || len(rangeResult.Verses) == 0 {
		httputil.Error(w, "Verse not found", http.StatusNotFound)
		return
	}

	if len(rangeResult.Verses) == 1 && rangeResult.Start == rangeResult.End {
		osisID := rangeResult.Verses[0].ID
		verse, err := storage.GetVerseByID(h.bible, osisID)
		if err != nil {
			httputil.Error(w, "Database error", http.StatusInternalServerError)
			return
		}
		if verse == nil {
			httputil.Error(w, "Verse not found", http.StatusNotFound)
			return
		}

		analysis, err := storage.GetVerseAnalysisByVerseID(h.bible, osisID)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (analysis): %v", err), http.StatusInternalServerError)
			return
		}

		locations, err := storage.GetLocationsByVerseID(h.bible, osisID)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (locations): %v", err), http.StatusInternalServerError)
			return
		}

		chapterLocations, err := storage.GetChapterLocations(h.bible, verse, locations)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (chapter locations): %v", err), http.StatusInternalServerError)
			return
		}

		people, err := storage.GetPeopleByVerseID(h.bible, osisID)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (people): %v", err), http.StatusInternalServerError)
			return
		}

		groups, err := storage.GetGroupsByVerseID(h.bible, osisID)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (groups): %v", err), http.StatusInternalServerError)
			return
		}

		events, err := storage.GetEventsByVerseID(h.bible, osisID)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (events): %v", err), http.StatusInternalServerError)
			return
		}

		setting, err := storage.GetVerseSetting(h.bible, osisID)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (setting): %v", err), http.StatusInternalServerError)
			return
		}

		world, err := storage.GetWorldContext(h.bible, osisID)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (world): %v", err), http.StatusInternalServerError)
			return
		}

		articles, err := storage.GetDictionaryArticlesByVerseID(h.bible, osisID, 12)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (articles): %v", err), http.StatusInternalServerError)
			return
		}

		external, err := storage.GetExternalContext(h.bible, osisID)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (external): %v", err), http.StatusInternalServerError)
			return
		}

		suggestions, err := storage.GetEntitySuggestions(h.bible, osisID)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (suggestions): %v", err), http.StatusInternalServerError)
			return
		}

		crossReferences, err := storage.GetCrossReferencesByVerseID(h.bible, osisID, pagination.Limit, pagination.Offset)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (cross_references): %v", err), http.StatusInternalServerError)
			return
		}

		notes, err := storage.GetNotesByVerseID(r.Context(), h.users, ownerID, osisID, pagination.Limit, pagination.Offset)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (notes): %v", err), http.StatusInternalServerError)
			return
		}

		lexiconByID := make(map[string]storage.LexiconEntry)
		for _, token := range analysis {
			if token.Lexicon != nil && token.Lexicon.StrongsID != "" {
				lexiconByID[token.Lexicon.StrongsID] = *token.Lexicon
			}
		}

		lexicon := make([]storage.LexiconEntry, 0, len(lexiconByID))
		for _, entry := range lexiconByID {
			lexicon = append(lexicon, entry)
		}

		response := VerseContextResponse{
			Verse:            verse,
			Analysis:         analysis,
			Lexicon:          lexicon,
			Locations:        locations,
			ChapterLocations: chapterLocations,
			People:           people,
			Groups:           groups,
			Events:           events,
			Setting:          setting,
			World:            world,
			Articles:         articles,
			External:         external,
			Suggestions:      suggestions,
			CrossReferences:  crossReferences,
			Notes:            notes,
		}

		httputil.Success(w, response, http.StatusOK, map[string]any{
			"limit":                  pagination.Limit,
			"offset":                 pagination.Offset,
			"cross_references_count": len(crossReferences),
			"notes_count":            len(notes),
		})
		return
	}

	analysisByVerse := map[string][]storage.VerseAnalysisToken{}
	flatAnalysis := make([]storage.VerseAnalysisToken, 0)
	lexiconByID := map[string]storage.LexiconEntry{}
	locationByID := map[string]storage.Location{}
	peopleByID := map[string]storage.Person{}
	groupsByID := map[string]storage.Group{}
	eventsByID := map[string]storage.Event{}
	crossReferences := make([]string, 0)
	seenCrossRefs := map[string]struct{}{}
	notesByID := map[int64]storage.Note{}
	notesOrdered := make([]storage.Note, 0)

	// Fetched once for the whole range rather than once per verse. Notes live in
	// Postgres, so the per-verse version cost a network round trip for every
	// verse in the range. The loop below still walks verses in order and dedupes
	// as it goes, so the resulting order is unchanged.
	verseIDs := make([]string, 0, len(rangeResult.Verses))
	for _, verse := range rangeResult.Verses {
		verseIDs = append(verseIDs, verse.ID)
	}
	notesByVerse, err := storage.GetNotesForVerseIDs(r.Context(), h.users, ownerID, verseIDs)
	if err != nil {
		httputil.Error(w, fmt.Sprintf("Database error (notes): %v", err), http.StatusInternalServerError)
		return
	}

	externalByID := map[string]storage.ExternalArticle{}
	externalOrdered := make([]storage.ExternalArticle, 0)
	suggestionsSeen := map[string]bool{}
	suggestionsOrdered := make([]storage.EntitySuggestion, 0)

	for _, verse := range rangeResult.Verses {
		analysis, err := storage.GetVerseAnalysisByVerseID(h.bible, verse.ID)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (analysis): %v", err), http.StatusInternalServerError)
			return
		}
		analysisByVerse[verse.ID] = analysis
		flatAnalysis = append(flatAnalysis, analysis...)
		for _, token := range analysis {
			if token.Lexicon != nil && token.Lexicon.StrongsID != "" {
				lexiconByID[token.Lexicon.StrongsID] = *token.Lexicon
			}
		}

		locations, err := storage.GetLocationsByVerseID(h.bible, verse.ID)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (locations): %v", err), http.StatusInternalServerError)
			return
		}
		for _, item := range locations {
			locationByID[item.ID] = item
		}

		people, err := storage.GetPeopleByVerseID(h.bible, verse.ID)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (people): %v", err), http.StatusInternalServerError)
			return
		}
		for _, item := range people {
			peopleByID[item.ID] = item
		}

		groups, err := storage.GetGroupsByVerseID(h.bible, verse.ID)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (groups): %v", err), http.StatusInternalServerError)
			return
		}
		for _, item := range groups {
			groupsByID[item.ID] = item
		}

		events, err := storage.GetEventsByVerseID(h.bible, verse.ID)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (events): %v", err), http.StatusInternalServerError)
			return
		}
		for _, item := range events {
			eventsByID[item.ID] = item
		}

		// Gathered across the range rather than from its first verse, unlike
		// the setting below: a range often spans two episodes, and taking only
		// the opening verse's articles would drop the background for the rest
		// of what the reader is looking at.
		external, err := storage.GetExternalContext(h.bible, verse.ID)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (external): %v", err), http.StatusInternalServerError)
			return
		}
		for _, item := range external {
			if _, seen := externalByID[item.ID]; seen {
				continue
			}
			externalByID[item.ID] = item
			externalOrdered = append(externalOrdered, item)
		}

		// One entity is named by many verses in a range, so the first
		// occurrence wins and the rest are dropped: the suggestions for
		// Jerusalem do not improve by being repeated once per verse.
		suggestions, err := storage.GetEntitySuggestions(h.bible, verse.ID)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (suggestions): %v", err), http.StatusInternalServerError)
			return
		}
		for _, item := range suggestions {
			key := item.Kind + "/" + item.EntityID
			if suggestionsSeen[key] {
				continue
			}
			suggestionsSeen[key] = true
			suggestionsOrdered = append(suggestionsOrdered, item)
		}

		refs, err := storage.GetCrossReferencesByVerseID(h.bible, verse.ID, 1000, 0)
		if err != nil {
			httputil.Error(w, fmt.Sprintf("Database error (cross_references): %v", err), http.StatusInternalServerError)
			return
		}
		for _, ref := range refs {
			if _, ok := seenCrossRefs[ref]; ok {
				continue
			}
			seenCrossRefs[ref] = struct{}{}
			crossReferences = append(crossReferences, ref)
		}

		for _, note := range notesByVerse[verse.ID] {
			if _, exists := notesByID[note.ID]; exists {
				continue
			}
			notesByID[note.ID] = note
			notesOrdered = append(notesOrdered, note)
		}
	}

	lexicon := make([]storage.LexiconEntry, 0, len(lexiconByID))
	for _, entry := range lexiconByID {
		lexicon = append(lexicon, entry)
	}
	locations := make([]storage.Location, 0, len(locationByID))
	for _, item := range locationByID {
		locations = append(locations, item)
	}
	people := make([]storage.Person, 0, len(peopleByID))
	for _, item := range peopleByID {
		people = append(people, item)
	}
	groups := make([]storage.Group, 0, len(groupsByID))
	for _, item := range groupsByID {
		groups = append(groups, item)
	}
	events := make([]storage.Event, 0, len(eventsByID))
	for _, item := range eventsByID {
		events = append(events, item)
	}

	// The setting is taken from the first verse of the range: a range sits in
	// one book, and the year of its opening verse is the one a reader is
	// orienting by.
	setting, err := storage.GetVerseSetting(h.bible, rangeResult.Verses[0].ID)
	if err != nil {
		httputil.Error(w, fmt.Sprintf("Database error (setting): %v", err), http.StatusInternalServerError)
		return
	}

	world, err := storage.GetWorldContext(h.bible, rangeResult.Verses[0].ID)
	if err != nil {
		httputil.Error(w, fmt.Sprintf("Database error (world): %v", err), http.StatusInternalServerError)
		return
	}

	articles, err := storage.GetDictionaryArticlesByVerseID(h.bible, rangeResult.Verses[0].ID, 12)
	if err != nil {
		httputil.Error(w, fmt.Sprintf("Database error (articles): %v", err), http.StatusInternalServerError)
		return
	}

	crossReferences = paginateStrings(crossReferences, pagination.Offset, pagination.Limit)
	notes := paginateNotes(notesOrdered, pagination.Offset, pagination.Limit)

	httputil.Success(w, VerseRangeContextResponse{
		Reference:       rangeResult.Reference,
		Start:           rangeResult.Start,
		End:             rangeResult.End,
		Verse:           &rangeResult.Verses[0],
		Verses:          rangeResult.Verses,
		Analysis:        flatAnalysis,
		AnalysisByVerse: analysisByVerse,
		Lexicon:         lexicon,
		Locations:       locations,
		People:          people,
		Groups:          groups,
		Events:          events,
		Setting:         setting,
		World:           world,
		Articles:        articles,
		External:        externalOrdered,
		Suggestions:     suggestionsOrdered,
		CrossReferences: crossReferences,
		Notes:           notes,
	}, http.StatusOK, map[string]any{
		"limit":                  pagination.Limit,
		"offset":                 pagination.Offset,
		"cross_references_count": len(crossReferences),
		"notes_count":            len(notes),
	})
}

// GetVerseCrossReferences handles GET /api/v1/verse/{osis_id}/cross-references
func (h *VerseHandler) GetVerseCrossReferences(w http.ResponseWriter, r *http.Request) {
	reference := chi.URLParam(r, "osis_id")
	rangeResult, err := storage.GetVerseRangeByReference(h.bible, reference)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	if rangeResult == nil || len(rangeResult.Verses) == 0 {
		httputil.Error(w, "Verse not found", http.StatusNotFound)
		return
	}

	pagination, err := httputil.ParsePagination(r, 50, 500)
	if err != nil {
		httputil.Error(w, "Invalid pagination parameters", http.StatusBadRequest)
		return
	}

	if len(rangeResult.Verses) == 1 && rangeResult.Start == rangeResult.End {
		references, err := storage.GetCrossReferencesByVerseID(h.bible, rangeResult.Verses[0].ID, pagination.Limit, pagination.Offset)
		if err != nil {
			httputil.Error(w, "Database error", http.StatusInternalServerError)
			return
		}

		httputil.Success(w, map[string]any{"verse_id": rangeResult.Verses[0].ID, "cross_references": references}, http.StatusOK, httputil.PaginationMeta(pagination, len(references)))
		return
	}

	references := make([]string, 0)
	seen := map[string]struct{}{}
	for _, verse := range rangeResult.Verses {
		items, err := storage.GetCrossReferencesByVerseID(h.bible, verse.ID, 1000, 0)
		if err != nil {
			httputil.Error(w, "Database error", http.StatusInternalServerError)
			return
		}
		for _, ref := range items {
			if _, ok := seen[ref]; ok {
				continue
			}
			seen[ref] = struct{}{}
			references = append(references, ref)
		}
	}

	total := len(references)
	references = paginateStrings(references, pagination.Offset, pagination.Limit)

	httputil.Success(w, VerseRangeCrossRefsResponse{
		Reference:       rangeResult.Reference,
		Start:           rangeResult.Start,
		End:             rangeResult.End,
		VerseID:         rangeResult.Verses[0].ID,
		CrossReferences: references,
	}, http.StatusOK, map[string]any{"limit": pagination.Limit, "offset": pagination.Offset, "count": len(references), "total": total})
}

// GetVerseAnalysis handles GET /api/v1/analysis/{osis_id}
func (h *VerseHandler) GetVerseAnalysis(w http.ResponseWriter, r *http.Request) {
	reference := chi.URLParam(r, "osis_id")
	rangeResult, err := storage.GetVerseRangeByReference(h.bible, reference)
	if err != nil {
		httputil.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	if rangeResult == nil || len(rangeResult.Verses) == 0 {
		httputil.Error(w, "Verse not found", http.StatusNotFound)
		return
	}

	if len(rangeResult.Verses) == 1 && rangeResult.Start == rangeResult.End {
		verse := rangeResult.Verses[0]
		analysis, err := storage.GetAnalysisByVerseID(h.bible, verse.ID)
		if err != nil {
			httputil.Error(w, "Database error", http.StatusInternalServerError)
			return
		}

		httputil.Success(w, map[string]interface{}{"verse": verse, "analysis": analysis}, http.StatusOK)
		return
	}

	analysisByVerse := map[string][]storage.VerseAnalysisToken{}
	flatAnalysis := make([]storage.VerseAnalysisToken, 0)
	for _, verse := range rangeResult.Verses {
		analysis, err := storage.GetAnalysisByVerseID(h.bible, verse.ID)
		if err != nil {
			httputil.Error(w, "Database error", http.StatusInternalServerError)
			return
		}
		analysisByVerse[verse.ID] = analysis
		flatAnalysis = append(flatAnalysis, analysis...)
	}

	httputil.Success(w, VerseRangeAnalysisResponse{
		Reference:       rangeResult.Reference,
		Start:           rangeResult.Start,
		End:             rangeResult.End,
		Verse:           &rangeResult.Verses[0],
		Verses:          rangeResult.Verses,
		Analysis:        flatAnalysis,
		AnalysisByVerse: analysisByVerse,
	}, http.StatusOK, map[string]any{"count": len(rangeResult.Verses)})
}

func paginateStrings(items []string, offset, limit int) []string {
	if offset >= len(items) {
		return []string{}
	}
	end := offset + limit
	if end > len(items) {
		end = len(items)
	}
	return items[offset:end]
}

func paginateNotes(items []storage.Note, offset, limit int) []storage.Note {
	if offset >= len(items) {
		return []storage.Note{}
	}
	end := offset + limit
	if end > len(items) {
		end = len(items)
	}
	return items[offset:end]
}
