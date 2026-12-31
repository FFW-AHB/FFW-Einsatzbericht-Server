CREATE TABLE members (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    first_name text NOT NULL CHECK (char_length(first_name) BETWEEN 1 AND 100),
    last_name text NOT NULL CHECK (char_length(last_name) BETWEEN 1 AND 100),
    birth date NOT NULL
);

CREATE TABLE member_rights (
    member_id bigint PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE,
    role smallint NOT NULL CHECK (role IN (1, 2, 3))
);

-- Keep numeric IDs only; no foreign keys so deletion leaves the audit entry.
CREATE TABLE audit_log (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    occurred_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    action text NOT NULL,
    actor_id bigint NOT NULL,
    member_id bigint NOT NULL
);
