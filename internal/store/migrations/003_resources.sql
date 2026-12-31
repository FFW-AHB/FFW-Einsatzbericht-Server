CREATE TABLE vehicles (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    name_key text COLLATE "C" NOT NULL UNIQUE
);

-- Keep resource subjects distinct from members, including after deletion.
ALTER TABLE audit_log
    ALTER COLUMN member_id DROP NOT NULL,
    ADD COLUMN resource_id bigint,
    ADD CONSTRAINT audit_log_one_subject CHECK ((member_id IS NULL) <> (resource_id IS NULL));

CREATE TABLE template_bundles (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    filename text NOT NULL CHECK (octet_length(filename) BETWEEN 6 AND 240),
    active boolean NOT NULL DEFAULT false,
    archive_hash bytea NOT NULL UNIQUE CHECK (octet_length(archive_hash) = 32),
    data bytea NOT NULL CHECK (octet_length(data) BETWEEN 1 AND 10485760)
);

-- Keep pins independently of payloads. Index a fixed-size key to support the
-- full template ID and version strings accepted by the app.
CREATE TABLE template_pins (
    identity_key bytea PRIMARY KEY CHECK (octet_length(identity_key) = 32),
    template_id text COLLATE "C" NOT NULL CHECK (octet_length(template_id) > 0),
    version text COLLATE "C" NOT NULL CHECK (octet_length(version) > 0),
    digest text NOT NULL CHECK (digest ~ '^sha256:[0-9a-f]{64}$')
);

CREATE TABLE bundle_templates (
    bundle_id bigint NOT NULL REFERENCES template_bundles(id) ON DELETE CASCADE,
    ordinal smallint NOT NULL CHECK (ordinal BETWEEN 0 AND 63),
    identity_key bytea NOT NULL REFERENCES template_pins(identity_key),
    name text NOT NULL CHECK (octet_length(name) BETWEEN 1 AND 100),
    PRIMARY KEY (bundle_id, ordinal),
    UNIQUE (bundle_id, identity_key)
);
