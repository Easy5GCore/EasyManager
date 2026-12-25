-- +goose Up
-- Passkeys (WebAuthn credentials) for two-factor and passwordless sign-in.
-- A credential holds only public data (public key, sign counter, flags).
-- It is bound to the host name it was registered on (rp_id).
-- webauthn_handle is the random user handle sent to authenticators, so the
-- database id never leaves EasyManager.

ALTER TABLE users ADD COLUMN webauthn_handle BINARY(32) NULL AFTER totp_enabled,
    ADD UNIQUE KEY uq_users_webauthn_handle (webauthn_handle);

CREATE TABLE passkeys (
    id              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    user_id         BIGINT UNSIGNED NOT NULL,
    credential_hash BINARY(32)      NOT NULL, -- SHA-256 of the credential ID
    rp_id           VARCHAR(253)    NOT NULL,
    name            VARCHAR(64)     NOT NULL,
    credential      JSON            NOT NULL,
    created_at      DATETIME(6)     NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    last_used_at    DATETIME(6)     NULL,
    UNIQUE KEY uq_passkeys_credential (credential_hash),
    KEY ix_passkeys_user (user_id),
    CONSTRAINT fk_passkeys_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE passkeys;
ALTER TABLE users DROP KEY uq_users_webauthn_handle, DROP COLUMN webauthn_handle;
