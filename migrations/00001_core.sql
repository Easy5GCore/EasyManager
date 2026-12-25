-- +goose Up
-- Core management-plane schema: users, roles, sessions, API tokens,
-- the append-only audit log, application settings and encrypted secrets.

CREATE TABLE users (
    id              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    username        VARCHAR(64)  NOT NULL,
    display_name    VARCHAR(128) NOT NULL DEFAULT '',
    password_hash   VARCHAR(255) NOT NULL,
    totp_secret_enc VARBINARY(512) NULL,
    totp_enabled    BOOLEAN      NOT NULL DEFAULT FALSE,
    disabled        BOOLEAN      NOT NULL DEFAULT FALSE,
    failed_logins   INT          NOT NULL DEFAULT 0,
    locked_until    DATETIME(6)  NULL,
    last_login_at   DATETIME(6)  NULL,
    created_at      DATETIME(6)  NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    updated_at      DATETIME(6)  NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
    UNIQUE KEY uq_users_username (username)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE roles (
    id          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    name        VARCHAR(64)  NOT NULL,
    description VARCHAR(255) NOT NULL DEFAULT '',
    builtin     BOOLEAN      NOT NULL DEFAULT FALSE,
    created_at  DATETIME(6)  NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    UNIQUE KEY uq_roles_name (name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE role_permissions (
    role_id    BIGINT UNSIGNED NOT NULL,
    permission VARCHAR(64) NOT NULL,
    PRIMARY KEY (role_id, permission),
    CONSTRAINT fk_rp_role FOREIGN KEY (role_id) REFERENCES roles(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE user_roles (
    user_id BIGINT UNSIGNED NOT NULL,
    role_id BIGINT UNSIGNED NOT NULL,
    PRIMARY KEY (user_id, role_id),
    CONSTRAINT fk_ur_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
    CONSTRAINT fk_ur_role FOREIGN KEY (role_id) REFERENCES roles(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- Session IDs are stored only as SHA-256 hashes.
CREATE TABLE sessions (
    id_hash      BINARY(32)      NOT NULL PRIMARY KEY,
    user_id      BIGINT UNSIGNED NOT NULL,
    csrf_token   CHAR(64)        NOT NULL,
    mfa_ok       BOOLEAN         NOT NULL DEFAULT FALSE,
    ip           VARCHAR(64)     NOT NULL DEFAULT '',
    user_agent   VARCHAR(255)    NOT NULL DEFAULT '',
    created_at   DATETIME(6)     NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    last_seen_at DATETIME(6)     NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    expires_at   DATETIME(6)     NOT NULL,
    KEY ix_sessions_user (user_id),
    KEY ix_sessions_expires (expires_at),
    CONSTRAINT fk_sessions_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- API tokens: "emgr_<prefix>_<secret>"; only the SHA-256 of the full token is stored.
CREATE TABLE api_tokens (
    id           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    user_id      BIGINT UNSIGNED NOT NULL,
    name         VARCHAR(128)    NOT NULL,
    prefix       CHAR(8)         NOT NULL,
    token_hash   BINARY(32)      NOT NULL,
    permissions  JSON            NULL,
    created_at   DATETIME(6)     NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    expires_at   DATETIME(6)     NULL,
    last_used_at DATETIME(6)     NULL,
    revoked      BOOLEAN         NOT NULL DEFAULT FALSE,
    UNIQUE KEY uq_api_tokens_prefix (prefix),
    KEY ix_api_tokens_user (user_id),
    CONSTRAINT fk_tokens_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- Append-only, hash-chained audit log. hash = SHA-256(prev_hash || canonical record).
CREATE TABLE audit_log (
    id          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    ts          DATETIME(6)     NOT NULL,
    actor_type  VARCHAR(16)     NOT NULL,
    actor_id    BIGINT UNSIGNED NULL,
    actor_name  VARCHAR(128)    NOT NULL DEFAULT '',
    ip          VARCHAR(64)     NOT NULL DEFAULT '',
    action      VARCHAR(96)     NOT NULL,
    target_type VARCHAR(64)     NOT NULL DEFAULT '',
    target_id   VARCHAR(255)    NOT NULL DEFAULT '',
    result      VARCHAR(16)     NOT NULL,
    error       TEXT            NULL,
    details     JSON            NULL,
    prev_hash   BINARY(32)      NOT NULL,
    hash        BINARY(32)      NOT NULL,
    KEY ix_audit_ts (ts),
    KEY ix_audit_action (action),
    KEY ix_audit_target (target_type, target_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- Single-row chain head, locked FOR UPDATE by each insert to serialise the chain.
CREATE TABLE audit_head (
    id   TINYINT UNSIGNED NOT NULL PRIMARY KEY,
    hash BINARY(32)       NOT NULL
) ENGINE=InnoDB;
INSERT INTO audit_head (id, hash) VALUES (1, UNHEX(REPEAT('00', 32)));

-- +goose StatementBegin
CREATE TRIGGER audit_log_no_update BEFORE UPDATE ON audit_log
FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'audit_log is append-only';
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER audit_log_no_delete BEFORE DELETE ON audit_log
FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'audit_log is append-only';
-- +goose StatementEnd

CREATE TABLE app_settings (
    name       VARCHAR(128) NOT NULL PRIMARY KEY,
    value      JSON         NOT NULL,
    updated_at DATETIME(6)  NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- Envelope-encrypted secrets (e.g. component DB passwords). The plaintext
-- never leaves the API process except to the agent at file-write time.
CREATE TABLE secrets (
    name        VARCHAR(128)   NOT NULL PRIMARY KEY,
    description VARCHAR(255)   NOT NULL DEFAULT '',
    ciphertext  VARBINARY(8192) NOT NULL,
    created_at  DATETIME(6)    NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    updated_at  DATETIME(6)    NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE secrets;
DROP TABLE app_settings;
DROP TRIGGER IF EXISTS audit_log_no_delete;
DROP TRIGGER IF EXISTS audit_log_no_update;
DROP TABLE audit_log;
DROP TABLE audit_head;
DROP TABLE api_tokens;
DROP TABLE sessions;
DROP TABLE user_roles;
DROP TABLE role_permissions;
DROP TABLE roles;
DROP TABLE users;
