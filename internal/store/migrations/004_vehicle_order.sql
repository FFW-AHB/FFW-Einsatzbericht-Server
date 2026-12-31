ALTER TABLE vehicles ADD COLUMN position bigint;
UPDATE vehicles SET position = id;
ALTER TABLE vehicles ALTER COLUMN position SET NOT NULL,
    ADD CONSTRAINT vehicles_position_positive CHECK (position > 0),
    ADD CONSTRAINT vehicles_position_unique UNIQUE (position) DEFERRABLE INITIALLY DEFERRED;
