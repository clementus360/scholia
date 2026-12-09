-- Heartbeat: a single row the API touches on every /healthz call.
--
-- Supabase pauses Free-plan projects after about a week without "user database
-- activity". A bare connection or `select 1` is not clearly enough to count, so
-- the health endpoint performs a real write here. The external pinger that keeps
-- the Render service awake therefore keeps the database awake as well.
--
-- Apply with:
--   psql "$DATABASE_URL" -f migrations/0003_heartbeat.sql

begin;

-- One row only, enforced by the check, so an unauthenticated caller hammering
-- /healthz rewrites a single tuple and cannot grow the table.
create table if not exists public.heartbeat (
    id      smallint    primary key default 1,
    beat_at timestamptz not null default now(),
    constraint heartbeat_single_row check (id = 1)
);

insert into public.heartbeat (id) values (1) on conflict (id) do nothing;

-- The public schema is exposed through Supabase's Data API. With RLS on and no
-- policies, the publishable key cannot read or write it; the API connects as the
-- table owner and bypasses RLS.
alter table public.heartbeat enable row level security;

comment on table public.heartbeat is
    'Touched by GET /healthz so Supabase sees database activity and does not pause the project.';

commit;
