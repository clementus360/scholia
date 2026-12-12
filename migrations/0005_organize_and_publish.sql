-- Organizing notes into folders and tags, and publishing a note read-only.
--
-- Adds:
--   notes.folder        one optional folder name per note ('' = no folder)
--   notes.tags          lower-case labels, normalized by the API
--   note_publications   a public, read-only link to one note
--
-- Folders are a plain string, not a table: a folder exists while a note is in
-- it, and renaming one is a bulk update the client can do note by note. The API
-- trims and bounds both columns (handlers/notes.go); nothing here re-checks
-- that, so a direct write could store values the API would have refused.
--
-- Apply with:
--   psql "$DATABASE_URL" -f migrations/0005_organize_and_publish.sql

begin;

-- ---------------------------------------------------------------------------
-- notes.folder, notes.tags
-- ---------------------------------------------------------------------------
alter table public.notes add column if not exists folder text   not null default '';
alter table public.notes add column if not exists tags   text[] not null default '{}';

-- ---------------------------------------------------------------------------
-- note_publications
-- ---------------------------------------------------------------------------
-- Publishing makes a note readable by anyone holding the token, signed in or
-- not, through GET /api/v1/public/notes/{token}. Unlike a share link it grants
-- no membership and no access to anything else on the note (comments, the
-- collaborative document, sharing). Unpublishing deletes the row, so the token
-- stops working at once; publishing again issues a new one.
create table if not exists public.note_publications (
    note_id      bigint      primary key references public.notes (id) on delete cascade,
    token        text        not null unique,
    published_by uuid        references auth.users (id) on delete set null,
    published_at timestamptz not null default now()
);

-- ---------------------------------------------------------------------------
-- Row Level Security
-- ---------------------------------------------------------------------------
-- As with the other note tables, the Go API connects as the database owner and
-- checks roles itself. RLS is enabled with no permissive policies as a
-- backstop: in particular, the tokens must not be listable through Supabase's
-- own API by anon or authenticated clients.
alter table public.note_publications enable row level security;

commit;
