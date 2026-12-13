# Scholia Backend API Guide

This guide is for frontend developers integrating with the Scholia backend.

## 1. Base URL

- Local: `http://localhost:8080`
- API prefix: `/api/v1`

Example full URL:

```text
http://localhost:8080/api/v1/books
```

## 2. Response Contract

All endpoints use the same envelope.

### Success shape

```json
{
  "success": true,
  "data": {},
  "meta": {
    "limit": 20,
    "offset": 0,
    "count": 20
  }
}
```

### Error shape

```json
{
  "success": false,
  "error": {
    "message": "Missing or invalid credentials"
  }
}
```

Notes:

- `data` can be an object or array.
- `meta` appears on endpoints that support pagination.
- Standard HTTP status codes are used (200, 201, 400, 401, 403, 404, 500).

## 3. Authentication

Auth is Supabase-backed. Users sign in on the client with any enabled provider
and the API verifies the resulting access token locally against the project's
public signing keys — no per-request round trip, and no credential held by this
server.

### Send auth in one of these headers

- `Authorization: Bearer <token>` — a Supabase access token, or an API key
- `X-API-Key: <token>` — an API key

### Auth check endpoint

- `GET /api/v1/auth/me` — returns `authenticated:false` with HTTP 200 when
  signed out, so the frontend can call it unconditionally

### Sign in

Authentication is handled entirely by Supabase on the client. Sign in with
`supabase-js` using any enabled provider — email/password, Google, magic link,
passkeys — then send the resulting access token:

```
Authorization: Bearer <access_token>
```

`supabase-js` refreshes the token automatically. This API has no sign-up or
sign-in endpoint by design: routing credentials through it would mean managing
refresh tokens server-side for no benefit. It only verifies tokens, against
public keys, with no network round trip per request.

Enabling a new provider needs **no backend change**.

### API keys

For scripts and integrations that cannot run Supabase's refresh cycle.

- `GET /api/v1/auth/api-keys` — list your keys (tokens are never returned)
- `POST /api/v1/auth/api-keys` — mint one; the plaintext token is in the response **once**
- `DELETE /api/v1/auth/api-keys/{key_id}` — revoke, effective immediately

Send keys as `Authorization: Bearer …` or `X-API-Key: …`. Two deliberate
restrictions: a key cannot manage keys (those endpoints require a session), and
a key cannot hold scopes beyond `read` and `write`.

### Profile and account

- `GET /api/v1/auth/profile` — `{ display_name, email, created_at }`. The
  display name is the one others see on comments, sharing lists and published
  pages (stored in `profiles`).
- `PUT /api/v1/auth/profile` — `{ "display_name": "Grace M." }`; trimmed, 1–80
  characters. Session only.
- `DELETE /api/v1/auth/account` — `{ "confirm": "<the account's email>" }`
  (or `"DELETE"` for an account without an email). Session only. Deletes the
  `auth.users` row; every table that references it cascades, so the user's
  notes, memberships, API keys and profile go too, and their comments on other
  people's notes stay with the author cleared. If the API's database role may
  not delete from `auth.users` the answer is `503` and nothing is deleted.

## 4. CORS for Local Testing

The backend includes a small CORS layer so browser-based frontend apps can call it from local dev servers.

### Default allowed origins

- `http://localhost:3000`
- `http://127.0.0.1:3000`
- `http://localhost:4173`
- `http://127.0.0.1:4173`
- `http://localhost:5173`
- `http://127.0.0.1:5173`
- `http://localhost:8080`
- `http://127.0.0.1:8080`

### Customize allowed origins

Set `SCHOLIA_CORS_ORIGINS` to a comma-separated list.

Example:

```bash
export SCHOLIA_CORS_ORIGINS="http://localhost:3000,http://localhost:5173"
```

### Notes

- `Authorization` and `X-API-Key` headers are allowed.
- Preflight `OPTIONS` requests are handled automatically.
- If you need to allow every origin temporarily, set `SCHOLIA_CORS_ORIGINS=*`.

## 5. Pagination

For paginated endpoints, use query params:

- `limit` (positive integer, capped per endpoint)
- `offset` (0 or more)

Example:

```text
GET /api/v1/books?limit=20&offset=40
```

Pagination metadata is returned in `meta`.

## 6. Canonical ID Behavior

- Verse IDs are normalized at the boundary (for example `gen.1.1` -> `GEN.1.1`).
- Book slugs are normalized to lowercase.
- Generic IDs are trimmed.

This helps clients send user-entered IDs without perfect casing.

## 7. Endpoint Map

### Verse and analysis

- `GET /verse/{osis_id}`
- `GET /verse/{osis_id}/context`
- `GET /verse/{osis_id}/cross-references`
- `GET /analysis/{osis_id}`

`GET /verse/{osis_id}`, `GET /verse/{osis_id}/context`, `GET /verse/{osis_id}/cross-references`, and `GET /analysis/{osis_id}` now accept either a single verse or a verse range.

Examples:

- Single verse: `GET /api/v1/verse/BSB.MAT.1.1`
- Human-readable single verse: `GET /api/v1/verse/John%201:1`
- Verse range: `GET /api/v1/verse/John%201:1-5`

Single-verse requests keep the existing response shape.

Range requests:

- `/verse/{osis_id}` returns `reference`, `start`, `end`, and `verses`.
- `/verse/{osis_id}/context` returns the same range fields plus aggregated entities (`people`, `groups`, `locations`, `events`, `lexicon`, `notes`, `cross_references`) and `analysis_by_verse`. It also includes legacy keys `verse` and flattened `analysis` for backward compatibility.
- `/verse/{osis_id}/cross-references` returns range fields plus `cross_references`, and includes `verse_id` for backward compatibility.
- `/analysis/{osis_id}` returns range fields plus `analysis_by_verse`, and also includes legacy keys `verse` and flattened `analysis`.

### Translations and chapter reading

- `GET /translations` — the translations the corpus offers, in display order
- `GET /verse/{osis_id}?translation=KJV` — same shapes as without the parameter
- `GET /chapter/{book}/{chapter}?translation=KJV` — one whole chapter

Verse ids, analysis, cross references and search are always BSB's; another
translation only swaps the text. With `?translation=`:

- omitted or `BSB` behaves exactly as before;
- an unknown id is a `400` (`"Unknown translation"`); ids are case-insensitive;
- each verse's `translation` field is the translation id;
- verses that translation lacks are left out of ranges and chapters (for
  example the WEB has no Romans 16:25-27, which it prints as 14:24-26), and a
  single missing verse is a `404` (`"Verse not found in this translation"`).

`/verse/{osis_id}` cannot express a whole chapter without knowing its last
verse (`JHN.3` is a 404), so reading views use `/chapter`. `{book}` accepts any
spelling verse references do: `JHN`, `john`, `1JN`, `Song of Songs`.

```json
// GET /api/v1/chapter/JHN/3?translation=KJV
{
  "success": true,
  "data": {
    "reference": "John 3",
    "book": "JHN",
    "chapter": 3,
    "verses": [
      { "id": "JHN.3.1", "translation": "KJV", "book": "John", "chapter": 3, "verse": 1,
        "text": "There was a man of the Pharisees, named Nicodemus, a ruler of the Jews:" }
    ]
  },
  "meta": { "chapter_count": 21 }
}
```

`404 "Chapter not found"` for an unknown book or a chapter past the end;
`400 "Invalid chapter"` for a non-numeric or non-positive chapter.

Verses of a non-BSB translation may carry `tags`: words of the text linked to
the original Greek or Hebrew words of the verse, by Strong's number, so a
client can offer the same word study it offers on BSB text. `start` and `end`
are offsets into `text` in UTF-16 code units (JavaScript string indexes);
`strongs` is in the `verse_analysis` form (`G3306`, `H0430`) and is always one
of the verse's own original words. Words without a trustworthy tag are simply
not tagged, so a verse may have few or none.

```json
{ "id": "JHN.15.5", "translation": "KJV", "text": "I am the vine, ye are the branches: He that abideth in me…",
  "tags": [ { "start": 5, "end": 13, "strongs": "G0288" }, { "start": 44, "end": 51, "strongs": "G3306" } ] }
```

### Discovery

- `GET /search?q=...&type=all|verse|entity&limit=...&offset=...`
- `GET /suggest?q=...&limit=...&offset=...`

### Lexicon

- `GET /lexicon/{strongs_id}?limit=...&offset=...`

This route now returns the lexicon entry plus an `occurrences` array from verse analysis. That lets the frontend show both the meaning and the actual word usage.

### Geography

- `GET /location/{location_id}`
- `GET /location/{location_id}/verses?limit=...&offset=...`

### History

- `GET /person/{person_id}`
- `GET /person/{person_id}/verses?limit=...&offset=...`
- `GET /group/{group_id}`
- `GET /group/{group_id}/members?limit=...&offset=...`
- `GET /event/{event_id}`
- `GET /event/{event_id}/participants?limit=...&offset=...`

### Navigation

- `GET /books?limit=...&offset=...`
- `GET /books/{slug}/chapters`
- `GET /timeline?limit=...&offset=...`

### Resolve

- `GET /resolve/{rec_id}`

### Notes

- Notes are user-owned. Authenticated users see their own notes and notes shared with them (`role` tells them apart).
- `GET /notes?limit=...&offset=...` (auth required). Every note includes `verse_ids`.
- `GET /notes/{note_id}` (auth required)
- `POST /notes` (auth required)
- `PUT /notes/{note_id}` (auth required; owner or editor)
- `DELETE /notes/{note_id}` (auth required; owner)
- `POST /notes/move` (auth required) — put notes in a folder; see below
- `POST /notes/starter` (auth required) — same body as `POST /notes`, but creates
  the note only if the caller has no notes at all: `{ "created": true, "note": … }`
  or `{ "created": false, "note": null }`. A per-user lock makes it safe to call
  twice at once; clients use it for the welcome note of a new account.
- `GET /notes/{note_id}/sharing` (owner) — members, invites, share link, and public `publication`
- `PUT /notes/{note_id}/publication` (owner) — publish read-only; returns the existing link if already published
- `DELETE /notes/{note_id}/publication` (owner) — unpublish; the token stops working at once
- `GET /public/notes/{token}` — **no auth**; a published note, read-only
- Notes shown inside `/verse/{osis_id}/context` are also filtered to the authenticated user.

Every note carries `folder` (`""` when none), `tags` (always an array) and
`published`. Publishing endpoints answer `404` when the caller cannot see the
note and `403` when they can but are not its owner.

```json
// PUT /api/v1/notes/42/publication  (no body)
{ "success": true, "data": { "token": "q7Hk…32 chars…", "published_at": "2026-12-12T09:30:00Z" } }

// DELETE /api/v1/notes/42/publication
{ "success": true, "data": { "published": false } }

// GET /api/v1/public/notes/{token}   (Cache-Control: public, max-age=60)
{
  "success": true,
  "data": {
    "title": "Sermon notes",
    "content": "<p>In the beginning…</p>",
    "owner_name": "Clement",
    "verse_ids": ["GEN.1.1", "JHN.1.1"],
    "published_at": "2026-12-12T09:30:00Z",
    "updated_at": "2026-12-12T09:41:12Z"
  }
}
```

An unknown or unpublished token is `404 "Note not found"`. The public shape
never includes the note id, the owner's id or email, or who it is shared with.

## 8. Response Structures

Below are practical TypeScript shapes for the most-used response payloads.

### Shared envelope

```ts
type ApiError = { message: string };

type ApiMeta = {
  limit?: number;
  offset?: number;
  count?: number;
  verses_count?: number;
  entities_count?: number;
  notes_count?: number;
  cross_references_count?: number;
  people_count?: number;
  groups_count?: number;
};

type ApiEnvelope<T> = {
  success: boolean;
  data?: T;
  error?: ApiError;
  meta?: ApiMeta;
};
```

### Core domain models

```ts
type Verse = {
  id: string;
  translation: string;
  book: string;
  chapter: number;
  verse: number;
  text: string;
  // Non-BSB translations only: words linked to the original, by Strong's
  // number; offsets are UTF-16 indexes into text.
  tags?: { start: number; end: number; strongs: string }[];
};

type VerseRange = {
  reference: string;
  start: string;
  end: string;
  verses: Verse[];
};

type VerseRangeCrossRefs = {
  reference: string;
  start: string;
  end: string;
  verse_id?: string;
  cross_references: string[];
};

type VerseRangeAnalysis = {
  reference: string;
  start: string;
  end: string;
  verse?: Verse;
  verses: Verse[];
  analysis: VerseAnalysisToken[];
  analysis_by_verse: Record<string, VerseAnalysisToken[]>;
};

type VerseRangeContext = {
  reference: string;
  start: string;
  end: string;
  verse?: Verse;
  verses: Verse[];
  analysis: VerseAnalysisToken[];
  analysis_by_verse: Record<string, VerseAnalysisToken[]>;
  lexicon: LexiconEntry[];
  locations: Location[];
  people: Person[];
  groups: Group[];
  events: Event[];
  setting?: VerseSetting;
  world?: WorldContext;
  articles: DictionaryArticle[];
  external: ExternalArticle[];
  suggestions: EntitySuggestion[];
  cross_references: string[];
  notes: Note[];
};

type Note = {
  id: number;
  title: string;
  main_reference: string;
  content: string;
  folder: string; // "" = no folder
  tags: string[]; // lower-case, never null
  published: boolean; // has a public read-only link
  verse_ids?: string[];
  role?: "owner" | "editor" | "commenter" | "viewer";
  owner_name?: string; // only on notes shared with you
  created_at?: string;
  updated_at?: string;
};

type Translation = {
  id: string; // "BSB", "KJV", "WEB", "ASV", "LSG"
  name: string;
  language: string; // BCP 47, e.g. "en", "fr"
  license: string;
};

type Chapter = {
  reference: string; // "John 3"
  book: string; // "JHN"
  chapter: number;
  verses: Verse[];
}; // meta: { chapter_count: number }

type NotePublication = { token: string; published_at: string };

type PublicNote = {
  title: string;
  content: string;
  owner_name: string;
  verse_ids: string[];
  published_at: string;
  updated_at: string;
};

// GET /notes/{note_id}/sharing
type SharingState = {
  members: { user_id: string; display_name: string; email: string; role: string; created_at: string }[];
  invites: { id: number; email: string; role: string; created_at: string }[];
  link: { token: string; role: string; created_at: string } | null;
  publication: NotePublication | null;
};

type Person = {
  id: string;
  name: string;
  lookup_name: string;
  gender: string;
  // Explicit dates only (75 and 64 people); absent otherwise. The source's
  // first- and last-mention years are not a lifespan and are not served.
  birth_year?: number;
  death_year?: number;
  summary?: string;       // one line identifying the person, when the source has a clean one
  verse_count: number;    // verses that name them
  dictionary_text: string;
  slug: string;
  also_called?: string;   // comma separated alternate names
  birth_place?: string;
  death_place?: string;
  relations?: PersonRelation[];
};

type PersonRelation = {
  relation: "father" | "mother" | "child" | "sibling" | "partner";
  id: string;
  name: string;
};

type Group = { id: string; name: string };

type Event = {
  id: string;
  title: string;
  start_date: string;
  duration: string;
  sort_key: number;
  notes?: string;
  part_of?: { id: string; title: string };   // the larger episode
  follows?: { id: string; title: string };   // the event before it
  followed_by?: { id: string; title: string }; // the event after it
  locations?: { id: string; name: string }[];
};

// When and where the passage sits. Every field is optional: the corpus dates
// about 90% of verses and names a writing place for only eleven books.
type VerseSetting = {
  year_num?: number;
  era?: {
    id: string;
    name: string;
    start_year: number;
    end_year: number;
    summary: string;
  };
  book?: {
    name: string;
    division?: string;
    testament?: string;
    year_written?: string;
    place_written?: string;
    writers?: string[];
  };
  // "verse" when the verse carries its own date; "event" when it does not and
  // year_num is the start of the shortest event (10 years at most) it belongs
  // to, so Luke 2:1 is dated by "Birth of Jesus"; "book" when neither exists
  // and only the era is known, inferred from the rest of its book.
  era_source?: "verse" | "event" | "book";
};

// The world outside the passage: who ruled the surrounding powers during its
// era, what was happening elsewhere, and background pieces on the period.
//
// Joined by ERA, not by year. The verse years use a traditional chronology and
// these dates use the conventional one; they disagree by up to fifty years in
// the Old Testament. `year_aligned` is true only where the two can be compared
// directly (the New Testament), and only then are `current`/`nearby` set.
type WorldContext = {
  era_id: string;
  era_name: string;
  year_aligned: boolean;
  // Set when the era spans more than 250 years and the passage is dated: the
  // rulers and events are then those within this many years (150) of it.
  window_years?: number;
  rulers: {
    id: string;
    name: string;
    title: string;
    region: string;
    start_year?: number;
    end_year?: number;
    note?: string;
    current: boolean;
  }[];
  events: {
    id: string;
    title: string;
    region: string;
    year?: number;
    summary?: string;
    nearby: boolean;
  }[];
  backgrounds: { id: string; region: string; title: string; body: string }[];
};

// Public-domain reference articles for terms the passage uses (Easton's, 1897).
// Articles about the verse's own people and places are excluded: those already
// travel on the person and location records.
type DictionaryArticle = {
  id: string;
  term: string;
  body: string;
  source: string;
  kind: string;
};

// Sourced background on the world a passage sits in, compiled by `cmd/harvest`
// into data/world/passage-context.json and quoted rather than summarised.
//
// `extract` is the opening of the source article, word for word; nothing in
// Scholia rewrites it. `revision` and `retrieved` pin the quotation to the
// version it was taken from, so a citation stays checkable after the live page
// moves on. `relevance` is the one field that came out of the compilation step
// rather than the source, and clients should label it as such rather than
// presenting it as the article's own words.
//
// `scope` says how specific the link is: "event" ties the article to the
// episode this verse belongs to, "book" to the book as a whole. `kind` splits
// two different claims and clients should keep them apart — "history" is the
// world around the passage (attested rulers, archaeology, empires), while
// "parallel" is another ancient text that resembles it, which is a contested
// comparison rather than a fact about the events.
type ExternalArticle = {
  id: string;
  wikidata_id: string;
  title: string;
  description: string;
  extract: string;
  url: string;
  revision: number;
  retrieved: string;
  license: string;
  relevance: string;
  scope: "event" | "book";
  kind: "history" | "parallel";
};

// Outside reading for the things a verse actually names, compiled by
// `cmd/resolve` into data/world/entity-links.json.
//
// Grouped by entity rather than flattened into a list, because the grouping is
// the justification: these articles are here *because* the verse names
// Melchizedek. Half of covered verses name a single entity, so for most of them
// this is one group and reads as a single card.
//
// `relation` is the field clients must respect. "primary" means the article is
// about the entity. "nearby" means only that it sits on the same ground — within
// 2.5km of an ancient site there is usually a modern village, and calling that
// the place would be a false claim. Quote a primary; reduce the rest to a chip.
//
// `neighbours` carry no extract. They are one hop out of the primary article in
// Wikidata, offered as somewhere to go next; a client that wants the text
// fetches it from Wikipedia's own CDN when a reader asks.
type EntitySuggestion = {
  kind: "person" | "place" | "event" | "group";
  entity_id: string;
  name: string;
  articles: EntityArticle[];   // primary first
  neighbours: { target_id: string; label: string; relation: string }[];
};

type EntityArticle = {
  id: string;
  wikidata_id: string;
  title: string;
  description: string;
  extract: string;
  url: string;
  revision: number;
  retrieved: string;
  license: string;
  relation: "primary" | "nearby";
  confidence: number;
  method: string;  // coordinate+name | coordinate | genealogy | class | name
  note: string;    // reader-facing sentence on why this link exists
};

type Location = {
  id: string;
  name: string;
  modern_name: string;
  latitude?: number;
  longitude?: number;
  feature_type: string;
  geometry_type: string;
  image_file: string;
  image_url: string;
  credit_url: string;
  image_author: string;
  source_info: string;
};

type LexiconData = LexiconEntry & {
  occurrences: LexiconOccurrence[];
};

type LexiconOccurrence = {
  verse_id: string;
  word_order: number;
  surface_word: string;
  english_gloss: string;
  morph_code: string;
  manuscript_type: string;
  morphology?: MorphologyEntry;
};
```

### Lexicon example

```ts
type LexiconResponse = ApiEnvelope<LexiconData>;

const example: LexiconData = {
  strongs_id: "G3056",
  word: "λόγος",
  transliteration: "logos",
  definition: "word, saying, message, discourse",
  occurrences: [
    {
      verse_id: "1CO.1.18",
      word_order: 2,
      surface_word: "λόγος",
      english_gloss: "message",
      morph_code: "N-NSM",
      manuscript_type: "NKO",
      morphology: {
        code: "N-NSM",
        short_def: "Noun Nominative Singular Masculine",
        long_exp: "a male PERSON OR THING that is doing something",
      },
    },
  ],
};
```

Frontend usage pattern:

- Render `word` and `transliteration` in the header.
- Render `definition` as the main gloss.
- Render `occurrences` as a list or table of actual verse hits.
- Use `surface_word` + `english_gloss` to show word-by-word meaning, not just dictionary meaning.

### Endpoint-specific `data` shapes

```ts
// GET /books
type BooksData = Book[];
type Book = {
  id: string;
  osis_name: string;
  book_name: string;
  testament: string;
  book_order: number;
  slug: string;
};

// GET /books/{slug}/chapters
type BookChaptersData = {
  book: Book;
  chapter_count: number;
  chapters: Chapter[];
};
type Chapter = {
  id: string;
  book_id: string;
  osis_ref: string;
  chapter_num: number;
};

// GET /verse/{osis_id}
type VerseData = Verse;

// GET /verse/{osis_id}/cross-references
type VerseCrossRefsData = {
  verse_id: string;
  cross_references: string[];
};
type VerseCrossRefsRangeData = VerseRangeCrossRefs;

// GET /analysis/{osis_id}
type VerseAnalysisData = {
  verse: Verse;
  analysis: VerseAnalysisToken[];
};
type VerseAnalysisRangeData = VerseRangeAnalysis;
type VerseAnalysisToken = {
  word_order: number;
  surface_word: string;
  english_gloss: string;
  strongs_id: string;
  morph_code: string;
  manuscript_type: string;
  lexicon?: LexiconEntry;
  morphology?: MorphologyEntry;
};
type LexiconEntry = {
  strongs_id: string;
  word: string;
  transliteration: string;
  definition: string;
};
type MorphologyEntry = {
  code: string;
  short_def: string;
  long_exp: string;
};

// GET /verse/{osis_id}/context
type VerseContextData = {
  verse: Verse;
  analysis: VerseAnalysisToken[];
  lexicon: LexiconEntry[];
  locations: Location[];
  people: Person[];
  groups: Group[];
  events: Event[];
  setting?: VerseSetting;
  world?: WorldContext;
  articles: DictionaryArticle[];
  external: ExternalArticle[];
  suggestions: EntitySuggestion[];
  cross_references: string[];
  notes: Note[];
};
type VerseContextRangeData = VerseRangeContext;

// GET /search
type SearchData = {
  query: string;
  type: "all" | "verse" | "entity";
  verses?: SearchVerseResult[];
  entities?: SearchEntityResult[];
};
type SearchVerseResult = Verse;
type SearchEntityResult = {
  type: "person" | "location" | "event";
  id: string;
  name: string;
  extra?: string;
};

// GET /suggest
type SuggestData = {
  query: string;
  suggestions: Suggestion[];
};
type Suggestion = {
  type: "person" | "location" | "lexicon" | "event";
  id: string;
  value: string;
};

// GET /event/{event_id}/participants
type EventParticipantsData = {
  event_id: string;
  participants: {
    people: Person[];
    groups: Group[];
  };
};

// GET /auth/me
type AuthMeData =
  | { authenticated: false }
  | {
      type: "api-key";
      user_id: string;
      key_id: string;
      subject: string;
      display_name?: string;
      scopes: string[];
      authenticated: true;
      authentication: "api-key";
    };
```

## 9. Notes Payloads

### Create note request

```json
{
  "title": "Sermon notes",
  "main_reference": "GEN.1.1",
  "content": "In the beginning...",
  "verse_ids": ["GEN.1.1", "JHN.1.1"],
  "folder": "Sermons",
  "tags": ["creation", "logos"]
}
```

`folder` and `tags` are optional (default `""` and `[]`). The server normalizes
them, and answers `400` when they are out of bounds:

- `folder` is trimmed; at most 80 characters.
- `tags` are trimmed and lower-cased; empty ones and duplicates are dropped;
  at most 20 tags of at most 40 characters each.

`verse_ids` supports both single references and ranges. Examples:

- `"JHN.1.1"`
- `"John 1:1"`
- `"John 1:1-5"`

Ranges are expanded server-side into individual verse IDs before persistence.

### Update note request

Same shape as create. `folder` and `tags` may be omitted (or `null`) to leave
them unchanged; send `""` / `[]` to clear them. The other fields are replaced
as before. Editors may change folder and tags, like the rest of the note.

### Move notes to a folder

`POST /notes/move` with `{ "note_ids": [42, 43], "folder": "Sermons · John" }`
sets the folder of those notes (`""` takes them out of any folder) and changes
nothing else. Unlike `PUT /notes/{note_id}` it never rewrites content, so it is
safe on a note someone is editing live. Folders organize the owner's list, so
only the caller's own notes move; other ids are skipped. Renaming a folder or
removing it is a move of every note in it. At most 1000 ids per request.

```json
{ "success": true, "data": { "folder": "Sermons · John", "moved": 2 } }
```

## 10. Frontend Integration Pattern

Use one HTTP helper to consistently handle auth and envelope parsing.

```ts
const API_BASE = "http://localhost:8080/api/v1";

type ApiEnvelope<T> = {
  success: boolean;
  data?: T;
  error?: { message: string };
  meta?: { limit?: number; offset?: number; count?: number };
};

async function apiFetch<T>(
  path: string,
  init: RequestInit = {},
  apiKey?: string
): Promise<ApiEnvelope<T>> {
  const headers = new Headers(init.headers || {});
  headers.set("Content-Type", "application/json");
  if (apiKey) headers.set("X-API-Key", apiKey);

  const res = await fetch(`${API_BASE}${path}`, { ...init, headers });
  const json = (await res.json()) as ApiEnvelope<T>;

  if (!res.ok || !json.success) {
    const message = json.error?.message || `Request failed (${res.status})`;
    throw new Error(message);
  }

  return json;
}
```

## 11. Storage Architecture and Auth Setup

Scholia uses two databases with deliberately different lifecycles:

| Data | Store | Lifecycle |
| --- | --- | --- |
| Bible corpus, lexicon, geography, history | Read-only SQLite baked into the image | Disposable — rebuilt from `data/` by `cmd/seed` |
| Accounts, API keys, notes | Supabase Postgres | Durable — survives every deploy |

These previously shared one SQLite file, which was also committed to git.
Rebuilding the corpus — or just switching branches — destroyed user accounts and
notes. Keeping them apart is what fixes that. `data/bible.db` is now gitignored
and generated, never committed.

### Regenerating the external historical context

`data/world/passage-context.json` holds the encyclopedia articles quoted in the
History tab. Unlike the rest of `data/`, it is not a third-party download: it is
compiled by `cmd/harvest` and committed, so `cmd/seed` never reaches the network
and a build cannot break because Wikipedia or a model API is down.

```bash
go run ./cmd/harvest -env ~/.config/scholia/.env -scope all \
  -out data/world/passage-context.json -progress /tmp/harvest.jsonl
```

It needs `OPENAI_API_KEY` or `GEMINI_API_KEY` (`-provider gemini`). A full run is
around 516 passages and takes a couple of hours; `-progress` checkpoints each one
so an interrupted run resumes where it stopped rather than starting over. Use
`-limit` and `-offset` to sample before committing to the whole thing.

The model's role is narrow by design, and worth preserving if this is ever
changed: it proposes candidate article titles and filters the results, and it
writes nothing a reader sees. Every proposed title must resolve to a real
Wikidata entity with an English Wikipedia article or it is dropped, and what gets
stored is that article's own opening text with the revision id it came from. A
hallucinated title therefore costs a wasted lookup rather than a false statement
in the app. See the header comment on `cmd/harvest/main.go`.

Required environment (see `.env.example` for the annotated version):

```bash
DATABASE_URL=…                    # Supabase Postgres, session pooler
SUPABASE_URL=…                    # https://<ref>.supabase.co
```

That is the whole server configuration. No Supabase API key is required: the API
only verifies tokens, using public keys. The publishable key belongs in your
frontend; the secret key is not used at all.

Full setup — project creation, applying the migrations in order
(`migrations/0001_init.sql` … `0006_provider_names.sql`), enabling
asymmetric JWT signing keys, and creating the first admin — is in
[`docs/supabase-setup.md`](docs/supabase-setup.md).

The project **must** use asymmetric JWT signing keys. Access tokens are verified
locally against the project's public keys, which is what keeps authentication
free of a network round trip per request; a project still on the legacy shared
HS256 secret publishes no usable public key and every token will fail to verify.

### Migration 0005: folders, tags and publishing

`migrations/0005_organize_and_publish.sql` adds `notes.folder`, `notes.tags`
and the `note_publications` table. It is idempotent; apply it after 0004:

```bash
psql "$DATABASE_URL" -f migrations/0005_organize_and_publish.sql
```

The API reads `folder`, `tags` and `note_publications` on every note query, so
deploy this migration **before** the API version that uses it.

### Migration 0006: names from Google

`migrations/0006_provider_names.sql` makes new accounts that sign in with
Google start with their Google name rather than the first half of their email,
and gives existing Google accounts that name where their profile still holds
that default (a name chosen in Settings is kept). The API does not depend on
it; apply it whenever:

```bash
psql "$DATABASE_URL" -f migrations/0006_provider_names.sql
```

### Corpus schema 5: translations

The corpus gained `translations` and `verse_texts` tables, built from
`data/translations/*.json`, and `corpus_meta.schema_version` is now 5. An API
started against an older `data/bible.db` rebuilds it (or refuses to start with
`SCHOLIA_AUTO_SEED=false`); rebuild by hand with `go run ./cmd/seed`.

### Corpus schema 6: tagged translations

`verse_texts` gained a `tags` column (the `tags` field above), the four
translation files under `data/translations/` were regenerated from tagged USFM,
and `corpus_meta.schema_version` is now 6. As with schema 5, an API started
against an older corpus rebuilds it.

### Corpus schema 7: people, articles and places

`corpus_meta.schema_version` is now 7; as before, an API started against an
older corpus rebuilds it. What changed in the verse context:

- `people[].birth_year`/`death_year` are explicit dates only, and `summary` and
  `verse_count` are new. People are ordered with the widely named (God) last.
- `articles` rejoins Easton's paragraphs into whole articles, follows "see X"
  stubs to their target, and leaves out everyday words ("hand", "father"),
  words in more than 1,000 verses ("Lord", "king"), terms inside a longer match
  ("east" in "east wind") and articles about the verse's own people.
- `groups` and group suggestions need two members named in the verse, not
  counting God, so "Genealogy of Jesus" no longer follows every mention of
  Abraham.
- `setting` dates an undated verse by its event (`era_source: "event"`), and
  `world` narrows long eras (`window_years`).
- `events[].followed_by` is new.
- `chapter_locations` (new): up to six places named elsewhere in the verse's
  chapter, nearest first, each with `named_in`, the verse naming it. Exodus
  14:21 names no place; the crossing is at Pi-hahiroth, named in 14:2.
- `GET /person/{id}/verses` now lists verses in canonical order.

### Data sources

Bible translations under `data/` (all public domain):

| Id | Translation | File | Source | License |
| --- | --- | --- | --- | --- |
| BSB | Berean Standard Bible | `data/BSB.json` | Pre-existing; same JSON shape as [scrollmapper/bible_databases](https://github.com/scrollmapper/bible_databases) | Public domain |
| KJV | King James Version (1769) | `data/translations/KJV.json` | [eBible.org `eng-kjv2006_usfm.zip`](https://ebible.org/Scriptures/eng-kjv2006_usfm.zip) | Public domain text¹ |
| WEB | World English Bible | `data/translations/WEB.json` | [eBible.org `engwebp_usfm.zip`](https://ebible.org/Scriptures/engwebp_usfm.zip) | Public domain² |
| ASV | American Standard Version (1901) | `data/translations/ASV.json` | [eBible.org `eng-asv_usfm.zip`](https://ebible.org/Scriptures/eng-asv_usfm.zip) | Public domain |
| LSG | Louis Segond (1910) | `data/translations/LSG.json` | [eBible.org `fraLSG_usfm.zip`](https://ebible.org/Scriptures/fraLSG_usfm.zip) | Public domain |

¹ The 1769 KJV text is public domain except in the UK, where the Crown's
letters patent apply.
² "World English Bible" is a trademark of eBible.org; the text is unmodified.

The four translation files are generated from those zips, which carry Strong's
numbers on most words, by `cmd/usfm2json`:

```bash
# unzip each into its own folder first, e.g. /tmp/usfm/eng-kjv2006/
go run ./cmd/usfm2json -id KJV -in /tmp/usfm/eng-kjv2006 -out data/translations/KJV.json
go run ./cmd/usfm2json -id WEB -in /tmp/usfm/engwebp     -out data/translations/WEB.json
go run ./cmd/usfm2json -id ASV -in /tmp/usfm/eng-asv     -out data/translations/ASV.json
go run ./cmd/usfm2json -id LSG -in /tmp/usfm/fraLSG      -out data/translations/LSG.json
```

The files keep every tag; the seeder decides which to serve. Only the KJV's
tags were checked by hand; the others come from an automatic aligner that is
often wrong about small words and sometimes systematically wrong about common
ones (the WEB tags "earth" as "heavens" 149 times). `internal/corpus/tags.go`
keeps a tag only when its number is one of the verse's own original words, it
is not on a function word (the, of, in, he; le, de, en, il), and the word is a
known rendering of the number: a BSB gloss, the lexicon's definition or a
common KJV pairing in English, or in French a pairing common in both
directions across the Segond. The result favours precision: about 260,000
words link in the KJV, 245,000 in the WEB and ASV and 150,000 in the Segond.

The seeder maps every translation onto BSB verse ids and keeps only ids BSB
has. The Segond numbers verses differently in places (Psalm titles as verse 1,
Hebrew chapter breaks such as Exodus 7:26-29 = 8:1-4). `internal/corpus/translations.go`
realigns it from verse counts alone, and drops the ten chapters where a verse is
split or merged mid-chapter rather than guess (1 Samuel 20, 1 Kings 22, Job 34,
Isaiah 64, Mark 9-10, Acts 19, 2 Corinthians 13, 3 John, Revelation 12).

## 12. Quick Test Commands

```bash
# Public read
curl -s "http://localhost:8080/api/v1/books?limit=2&offset=0" | jq .

# Auth session (anonymous)
curl -s "http://localhost:8080/api/v1/auth/me" | jq .

# Auth session (signed in). TOKEN is a Supabase access token —
# `supabase.auth.getSession()` in the browser, or the redemption response below.
curl -s "http://localhost:8080/api/v1/auth/me" -H "Authorization: Bearer $TOKEN" | jq .

# Protected write
curl -s -X POST "http://localhost:8080/api/v1/notes" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"title":"Demo","main_reference":"GEN.1.1","content":"...","verse_ids":["GEN.1.1"]}' | jq .

# Mint an API key for a script (session auth required)
curl -s -X POST "http://localhost:8080/api/v1/auth/api-keys" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"label":"my script","scopes":["read"]}' | jq .

# Use that key (the token is only shown once, at creation)
curl -s "http://localhost:8080/api/v1/notes" -H "X-API-Key: sk_scholia_..." | jq .

# Revoke it
curl -s -X DELETE "http://localhost:8080/api/v1/auth/api-keys/$KEY_ID" \
  -H "Authorization: Bearer $TOKEN" | jq .
```

## 13. Frontend Change Log and Migration Notes

This section summarizes all frontend-relevant changes introduced in the recent backend updates.


### Regenerating the entity links

`data/world/entity-links.json` holds the articles matched to the corpus's own
people, places, events and groups. Unlike the passage context beside it, no
model is involved at any stage, so this can be re-run as often as you like for
nothing.

```bash
go run ./cmd/resolve -kind all -workers 10 \
  -out data/world/entity-links.json -progress /tmp/resolve.jsonl
```

Around 5,100 entities at roughly 33 a minute, so about two and a half hours.
`-progress` checkpoints each one, so an interrupted run resumes rather than
starting over. `-kind` narrows it to `people`, `places`, `events` or `groups`,
and `-limit`/`-offset` take a sample first.

Each entity is matched on evidence the corpus already holds, never by asking
anything to guess:

  - **Places by coordinate.** A position survives every spelling the corpus and
    Wikidata disagree about. But proximity is not identity: within 2.5km of an
    ancient site there is usually a modern village, and an early draft duly
    reported Ramah as the town of Moran and Allon as a Mamluk caravanserai. A
    hit only becomes the article *for* a place when its label also matches a
    name the corpus knows; everything else is offered as being nearby, which is
    what it is. Roughly a fifth of locations carry the corpus's own
    disambiguating suffix — "Ramah 3" — which is stripped for matching only.

  - **People by genealogy.** Wikidata's search ranks "Saul" as a male given name
    first, the apostle third and the king twelfth, behind a footballer. Nothing
    in that ordering knows which Saul a verse in 1 Samuel means, but the corpus
    does: `person_relations` records that his father was Kish and his children
    were Jonathan and Michal, and Wikidata records the same. Candidates are
    scored on that overlap, and when nothing overlaps the result is no link
    rather than the apostle.

An entity that cannot be matched gets nothing. That is the right outcome for the
long tail of genealogy-only names no encyclopedia covers, and it is why the
file's coverage is lower than the entity count and should stay that way.
### What changed

1. Unified API envelope is now standard everywhere

- Frontend should always parse responses as `{ success, data, error, meta }`.
- Error handling should read `error.message` instead of relying only on HTTP status.

2. Verse IDs and slugs are normalized at request boundaries

- Inputs like `gen.1.1` and `GEN.1.1` resolve consistently.
- Human-readable references like `John 1:1` are accepted by verse endpoints.

3. Verse range support was added across core verse surfaces

- The following now accept single verse or range:
  - `GET /api/v1/verse/{osis_id}`
  - `GET /api/v1/verse/{osis_id}/context`
  - `GET /api/v1/verse/{osis_id}/cross-references`
  - `GET /api/v1/analysis/{osis_id}`
- Range examples include `John 1:1-5`.

4. Backward compatibility fields were preserved for range responses

- Context and analysis range payloads still include legacy `verse` and flattened `analysis`.
- Cross-reference range payloads include legacy `verse_id`.
- Existing single-verse UI code should keep working while range-capable UI is added.

5. Notes became user-private and auth-scoped

- Notes are no longer globally shared.
- Authenticated users only see their own notes.
- Notes inside verse context are filtered by the current authenticated user.

6. Notes read routes are no longer public

- `GET /notes` and `GET /notes/{note_id}` now require auth with `read` scope.
- Existing frontend flows that loaded notes anonymously must now attach an API key.

7. Range references in note payloads are now supported

- `verse_ids` can include single references or ranges.
- Ranges are expanded server-side into individual verse IDs before save.

8. **Breaking:** authentication moved to Supabase, invites removed

- Sign-up and sign-in happen on the client via `supabase-js` with any enabled
  provider (email, Google, magic link, passkeys). This API has no sign-in route.
- Send `Authorization: Bearer <access_token>`; `supabase-js` handles refresh.
- The old permanent API key and the invite-code flow are gone, along with
  `POST /api/v1/auth/exchange-code` and `POST /api/v1/admin/invites`.
- Access is open: anyone signed in can read and write their own notes. Notes
  stay private to their owner.

9. API keys are now self-service

- `GET`/`POST /api/v1/auth/api-keys`, `DELETE /api/v1/auth/api-keys/{key_id}`.
- For scripts that cannot run a refresh cycle. Session-authenticated only; a key
  cannot mint or revoke keys.

10. Lexicon endpoint now includes usage occurrences

- `GET /api/v1/lexicon/{strongs_id}` returns entry data plus `occurrences` from verse analysis.
- Frontend can render dictionary meaning and contextual usage from one request.

### Frontend migration checklist

1. Ensure all API calls parse the shared envelope and show `error.message` on failure.
2. Install `supabase-js` and initialise it with your project URL and
   **publishable** key (`sb_publishable_…`). Never put the secret key in the
   frontend.
3. Replace the stored API key with a Supabase session. Build sign-in with
   whichever providers you enable — `signInWithPassword`, `signInWithOAuth({provider:'google'})`,
   `signInWithOtp` for magic links.
4. Attach `Authorization: Bearer ${session.access_token}` to every authenticated
   request, reading the session from `supabase.auth.getSession()` so you always
   get the refreshed token.
5. Subscribe to `supabase.auth.onAuthStateChange` to react to sign-in, sign-out
   and token refresh rather than caching the token yourself.
6. Add auth bootstrap on app load using `GET /api/v1/auth/me`. It returns
   `authenticated:false` with HTTP 200 when signed out, so it is safe to call
   unconditionally.
7. Update verse, context, cross-reference, and analysis screens to handle range payloads.
8. Keep existing single-verse rendering path, but branch to range rendering when `verses` exists.
9. Update note editor to allow range references in `verse_ids`.
10. Note `created_at` / `updated_at` are RFC 3339 (`2026-07-28T06:11:36+02:00`)
    rather than SQLite's `2026-07-28 06:11:36`.

### Recommended frontend response handling pattern for verse endpoints

1. Detect range payload by checking `data.verses` and `data.start` plus `data.end`.
2. If absent, fall back to legacy single-verse fields.
3. For analysis/context range responses, prefer `analysis_by_verse` for grouped rendering.
4. Use legacy flattened `analysis` only for backward-compatible components.
