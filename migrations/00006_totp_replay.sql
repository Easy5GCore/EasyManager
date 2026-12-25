-- +goose Up
-- The last accepted authenticator-app time step, so a code can't be used
-- twice.
ALTER TABLE users ADD COLUMN totp_last_step BIGINT NULL AFTER totp_enabled;

-- +goose Down
ALTER TABLE users DROP COLUMN totp_last_step;
