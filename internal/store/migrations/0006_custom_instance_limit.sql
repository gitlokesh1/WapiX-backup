-- WapiX custom instance limit (13 Dec 2026): Business plan 20
-- instance ka hai; koi customer zyada mange to admin usi customer
-- ki seema alag se tay kar sakta hai. NULL = plan wali seema.
-- Migration surakshit hai: sirf naya column judta hai.

ALTER TABLE customers
    ADD COLUMN custom_instance_limit INT
        CHECK (custom_instance_limit IS NULL OR custom_instance_limit > 0);
