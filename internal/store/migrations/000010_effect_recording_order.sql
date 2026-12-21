-- M7 slice S2 (M7-Q20): recorded orders every effect across the Work Items by when the store first recorded it, an
-- identity that the upsert of a stored effect never changes. The effect worker takes the Work Items whose next effects
-- are due at the same time in this order, so the Work Items that one Dispatcher Turn started are admitted in the order
-- it started them. Existing effects are numbered in no particular order.
ALTER TABLE public.coordinator_effects
    ADD COLUMN recorded bigint GENERATED ALWAYS AS IDENTITY;
