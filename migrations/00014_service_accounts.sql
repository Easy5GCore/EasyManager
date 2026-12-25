-- +goose Up
-- Service accounts and source-bound API tokens.
--
-- users.kind: 'user' (a person who signs in) or 'service' (a machine: no
-- password, no sign-in; its API tokens are its only credentials).
-- api_tokens.allowed_sources: JSON list of CIDRs the token may be used from
-- (NULL: anywhere); last_used_ip records the last source.
ALTER TABLE users
    ADD COLUMN kind VARCHAR(16) NOT NULL DEFAULT 'user',
    ADD COLUMN description VARCHAR(255) NOT NULL DEFAULT '';
ALTER TABLE api_tokens
    ADD COLUMN allowed_sources JSON NULL,
    ADD COLUMN last_used_ip VARCHAR(64) NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE api_tokens DROP COLUMN last_used_ip, DROP COLUMN allowed_sources;
ALTER TABLE users DROP COLUMN description, DROP COLUMN kind;
