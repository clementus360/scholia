-- Note sharing, block comments and live collaborative editing.
--
-- Adds:
--   note_members      who a note is shared with, and in what role
--   note_invites      email invitations for people without an account yet
--   note_share_links  one revocable link per note that grants a role
--   note_comments     comment threads anchored to a block of a note
--   note_doc_updates  the note's collaborative (Yjs) document, as an update log
--
-- Roles, weakest to strongest: viewer < commenter < editor < owner. The owner
-- is notes.owner_user_id and is never stored in note_members.
--
-- Apply with:
--   psql "$DATABASE_URL" -f migrations/0004_note_collaboration.sql

begin;

-- ---------------------------------------------------------------------------
-- note_members
-- ---------------------------------------------------------------------------
create table if not exists public.note_members (
    note_id    bigint      not null references public.notes (id) on delete cascade,
    user_id    uuid        not null references auth.users (id) on delete cascade,
    role       text        not null,
    added_by   uuid        references auth.users (id) on delete set null,
    created_at timestamptz not null default now(),
    updated_at timestamptz not null default now(),
    primary key (note_id, user_id),
    constraint note_members_role_valid check (role in ('viewer', 'commenter', 'editor'))
);

-- "Notes shared with me" is the hot lookup.
create index if not exists idx_note_members_user on public.note_members (user_id);

drop trigger if exists note_members_touch_updated_at on public.note_members;
create trigger note_members_touch_updated_at
    before update on public.note_members
    for each row execute function public.touch_updated_at();

-- ---------------------------------------------------------------------------
-- note_invites
-- ---------------------------------------------------------------------------
-- An invitation to an email address with no confirmed account behind it yet.
-- It turns into a note_members row the first time someone with that confirmed
-- email lists their notes. No email is sent by the API: it holds no Supabase
-- credential and no mail provider.
create table if not exists public.note_invites (
    id         bigint      generated always as identity primary key,
    note_id    bigint      not null references public.notes (id) on delete cascade,
    email      text        not null,
    role       text        not null,
    invited_by uuid        references auth.users (id) on delete set null,
    created_at timestamptz not null default now(),
    constraint note_invites_role_valid check (role in ('viewer', 'commenter', 'editor')),
    constraint note_invites_email_lower check (email = lower(email))
);

create unique index if not exists idx_note_invites_note_email on public.note_invites (note_id, email);
create index if not exists idx_note_invites_email on public.note_invites (email);

-- ---------------------------------------------------------------------------
-- note_share_links
-- ---------------------------------------------------------------------------
-- Opening the link while signed in makes the caller a member with the link's
-- role. The token is stored as-is so the owner can copy the link again later:
-- it grants access to one note only and is revoked by deleting the row.
create table if not exists public.note_share_links (
    note_id    bigint      primary key references public.notes (id) on delete cascade,
    token      text        not null unique,
    role       text        not null,
    created_by uuid        references auth.users (id) on delete set null,
    created_at timestamptz not null default now(),
    updated_at timestamptz not null default now(),
    constraint note_share_links_role_valid check (role in ('viewer', 'commenter', 'editor'))
);

drop trigger if exists note_share_links_touch_updated_at on public.note_share_links;
create trigger note_share_links_touch_updated_at
    before update on public.note_share_links
    for each row execute function public.touch_updated_at();

-- ---------------------------------------------------------------------------
-- note_comments
-- ---------------------------------------------------------------------------
-- block_id is the editor's stable data-id for the block the thread is on. It
-- has no foreign key: blocks live inside the document. When a block is deleted
-- its comments remain, and quote keeps the block's text so they still make
-- sense. Replies point at their thread's root through parent_id.
create table if not exists public.note_comments (
    id             bigint      generated always as identity primary key,
    note_id        bigint      not null references public.notes (id) on delete cascade,
    block_id       text        not null,
    parent_id      bigint      references public.note_comments (id) on delete cascade,
    author_user_id uuid        references auth.users (id) on delete set null,
    body           text        not null,
    quote          text        not null default '',
    resolved_at    timestamptz,
    resolved_by    uuid        references auth.users (id) on delete set null,
    created_at     timestamptz not null default now(),
    updated_at     timestamptz not null default now(),
    constraint note_comments_body_not_empty check (length(btrim(body)) > 0)
);

create index if not exists idx_note_comments_note on public.note_comments (note_id, created_at, id);

drop trigger if exists note_comments_touch_updated_at on public.note_comments;
create trigger note_comments_touch_updated_at
    before update on public.note_comments
    for each row execute function public.touch_updated_at();

-- ---------------------------------------------------------------------------
-- note_doc_updates
-- ---------------------------------------------------------------------------
-- The collaborative document is a Yjs doc. Yjs updates merge in any order and
-- applying one twice is harmless, so the server never has to understand them:
-- it stores each one, and clients merge. Clients periodically replace a prefix
-- of the log with one merged snapshot ("compaction"). Rows newer than the
-- compacted prefix are untouched, so compaction never races a concurrent edit.
--
-- notes.content stays the HTML rendering of this document. The verse links,
-- excerpts and verse-page note lists keep reading it.
create table if not exists public.note_doc_updates (
    id         bigint      generated always as identity primary key,
    note_id    bigint      not null references public.notes (id) on delete cascade,
    data       bytea       not null,
    created_at timestamptz not null default now()
);

create index if not exists idx_note_doc_updates_note on public.note_doc_updates (note_id, id);

-- ---------------------------------------------------------------------------
-- note_role: the calling user's role on a note, or null for no access.
-- ---------------------------------------------------------------------------
-- The Go API has its own copy of this logic (storage.NoteRole). This one exists
-- for the Realtime authorization policies below, which run inside Postgres.
-- security definer so it can read notes and note_members past their RLS.
--
-- It deliberately takes no user argument and answers only for auth.uid().
-- Signed-in users can call it directly through Supabase's API, and a version
-- that accepted any user id would let anyone look up who has access to what.
create or replace function public.note_role(p_note_id bigint)
returns text
language sql
stable
security definer
set search_path = public
as $$
    select case
        when n.owner_user_id = (select auth.uid()) then 'owner'
        else (select m.role from public.note_members m
              where m.note_id = n.id and m.user_id = (select auth.uid()))
    end
    from public.notes n
    where n.id = p_note_id;
$$;

revoke all on function public.note_role(bigint) from public, anon;
grant execute on function public.note_role(bigint) to authenticated;

-- Realtime topics are named 'note:<id>'. Anything else yields null, so a
-- malformed topic can never be cast into an error inside a policy.
create or replace function public.note_id_from_topic(p_topic text)
returns bigint
language sql
immutable
as $$
    select case
        when p_topic ~ '^note:[0-9]{1,18}$' then substring(p_topic from 6)::bigint
    end;
$$;

grant execute on function public.note_id_from_topic(text) to authenticated;

-- ---------------------------------------------------------------------------
-- Row Level Security
-- ---------------------------------------------------------------------------
-- As with notes, the Go API connects as the database owner and checks roles
-- itself. RLS is enabled with no permissive policies as a backstop.
alter table public.note_members     enable row level security;
alter table public.note_invites     enable row level security;
alter table public.note_share_links enable row level security;
alter table public.note_comments    enable row level security;
alter table public.note_doc_updates enable row level security;

-- ---------------------------------------------------------------------------
-- Realtime authorization
-- ---------------------------------------------------------------------------
-- Live editing travels over Supabase Realtime broadcast on private channels.
-- Anyone with access may listen. Only owners and editors may send: everything
-- sent on the channel (document updates, cursors) is applied by other clients,
-- and a viewer must not be able to inject edits that an editor's client would
-- then save.
--
-- The client joins with { private: true }, which is what makes Realtime check
-- these policies. Turning off "Allow public access" in the Realtime settings is
-- recommended too, so no client can join a note's topic as a public channel.
drop policy if exists note_channel_receive on realtime.messages;
create policy note_channel_receive on realtime.messages
    for select to authenticated
    using (
        realtime.messages.extension in ('broadcast', 'presence')
        and public.note_role(public.note_id_from_topic((select realtime.topic()))) is not null
    );

drop policy if exists note_channel_send on realtime.messages;
create policy note_channel_send on realtime.messages
    for insert to authenticated
    with check (
        realtime.messages.extension in ('broadcast', 'presence')
        and public.note_role(public.note_id_from_topic((select realtime.topic()))) in ('owner', 'editor')
    );

commit;
