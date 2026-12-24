-- Whether a Work Item and its Linked Issue were left in different states, one closed and the other not, while the
-- collaboration with GitHub was turned off (UI-Q42). Unlike mirror_state_waits, it asks for no write.
ALTER TABLE public.coordinator_work_items ADD COLUMN mirror_left_apart boolean DEFAULT false NOT NULL;
