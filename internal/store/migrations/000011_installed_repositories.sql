-- Whether Omnigrex is installed on the repository, so that people can create Work Items in it (UI-Q4). The Code Host tells
-- that, so it is false until the first list from there.
ALTER TABLE public.code_repositories ADD COLUMN installed boolean DEFAULT false NOT NULL;
