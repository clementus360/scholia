-- Names from Google (or another OAuth provider) for new profiles.
--
-- Supabase stores what Google returns at sign-in in raw_user_meta_data:
-- full_name / name and avatar_url / picture. The trigger from 0001 only read
-- display_name, which email sign-up sets and Google never does, so a Google
-- account started out named after the first half of its email address.
--
-- This migration:
--   1. makes the trigger prefer the provider's name for new accounts;
--   2. gives existing accounts their provider name, but only where the profile
--      still holds the automatic default (the email's local part), so a name
--      someone chose in Settings is never overwritten.
--
-- The picture is not copied: the app reads it from the signed-in session, and
-- only ever shows a person their own.
--
-- Idempotent; apply after 0005.

begin;

create or replace function public.handle_new_user()
returns trigger
language plpgsql
security definer
set search_path = public
as $$
begin
    insert into public.profiles (id, display_name)
    values (
        new.id,
        coalesce(
            nullif(btrim(new.raw_user_meta_data ->> 'display_name'), ''),
            nullif(btrim(new.raw_user_meta_data ->> 'full_name'), ''),
            nullif(btrim(new.raw_user_meta_data ->> 'name'), ''),
            split_part(new.email, '@', 1)
        )
    )
    on conflict (id) do nothing;
    return new;
end;
$$;

update public.profiles p
set display_name = left(coalesce(
        nullif(btrim(u.raw_user_meta_data ->> 'full_name'), ''),
        nullif(btrim(u.raw_user_meta_data ->> 'name'), '')
    ), 80),
    updated_at = now()
from auth.users u
where u.id = p.id
  and coalesce(
        nullif(btrim(u.raw_user_meta_data ->> 'full_name'), ''),
        nullif(btrim(u.raw_user_meta_data ->> 'name'), '')
      ) is not null
  and (p.display_name is null
       or p.display_name = ''
       or p.display_name = split_part(u.email, '@', 1));

commit;
