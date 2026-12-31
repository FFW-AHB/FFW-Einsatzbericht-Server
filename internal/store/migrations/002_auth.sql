CREATE TABLE credentials (
    member_id bigint PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE,
    username text UNIQUE,
    password_hash text,
    totp_secret text,
    last_totp_step bigint CHECK (last_totp_step >= 0),
    generation bigint NOT NULL DEFAULT 1 CHECK (generation > 0),
    CHECK (username IS NOT NULL OR (password_hash IS NULL AND totp_secret IS NULL)),
    CHECK (totp_secret IS NOT NULL OR last_totp_step IS NULL)
);

CREATE TABLE auth_invites (
    key_digest bytea PRIMARY KEY CHECK (octet_length(key_digest) = 32),
    member_id bigint NOT NULL UNIQUE REFERENCES credentials(member_id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);

CREATE TABLE auth_sessions (
    key_digest bytea PRIMARY KEY CHECK (octet_length(key_digest) = 32),
    member_id bigint NOT NULL REFERENCES credentials(member_id) ON DELETE CASCADE,
    generation bigint NOT NULL CHECK (generation > 0),
    stage text NOT NULL CHECK (stage IN ('full', 'otp', 'enroll')),
    expires_at timestamptz NOT NULL
);
CREATE INDEX auth_sessions_member_id_idx ON auth_sessions(member_id);
CREATE INDEX auth_sessions_expires_at_idx ON auth_sessions(expires_at);

CREATE TABLE auth_recovery (
    member_id bigint NOT NULL REFERENCES credentials(member_id) ON DELETE CASCADE,
    code_digest bytea NOT NULL CHECK (octet_length(code_digest) = 32),
    PRIMARY KEY (member_id, code_digest)
);
