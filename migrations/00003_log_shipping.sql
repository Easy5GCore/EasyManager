-- +goose Up
-- Log shipping destinations: remote servers that receive batches of the
-- central log over SFTP. The client private key of each destination is in
-- the secret store (secrets.name = 'logship.<id>.ssh_key'), never here.

CREATE TABLE log_destinations (
    id                   BIGINT UNSIGNED  NOT NULL AUTO_INCREMENT PRIMARY KEY,
    name                 VARCHAR(64)      NOT NULL,
    host                 VARCHAR(253)     NOT NULL,
    port                 INT UNSIGNED     NOT NULL DEFAULT 22,
    username             VARCHAR(64)      NOT NULL,
    remote_dir           VARCHAR(512)     NOT NULL,
    functions            TEXT             NOT NULL,          -- JSON array of function IDs; [] = all
    max_priority         TINYINT UNSIGNED NOT NULL DEFAULT 6, -- ship priority <= this
    interval_seconds     INT UNSIGNED     NOT NULL DEFAULT 300,
    format               VARCHAR(16)      NOT NULL DEFAULT 'jsonl', -- jsonl|syslog
    gzip                 BOOLEAN          NOT NULL DEFAULT TRUE,
    enabled              BOOLEAN          NOT NULL DEFAULT FALSE,
    public_key           VARCHAR(1024)    NOT NULL DEFAULT '', -- authorized_keys format
    public_key_fp        VARCHAR(128)     NOT NULL DEFAULT '',
    host_key             VARCHAR(8192)    NOT NULL DEFAULT '', -- pinned, authorized_keys format
    host_key_fp          VARCHAR(128)     NOT NULL DEFAULT '',
    host_key_accepted_at DATETIME(6)      NULL,
    journal_cursor       VARCHAR(512)     NOT NULL DEFAULT '', -- last journald entry examined
    start_at             DATETIME(6)      NOT NULL,            -- where shipping starts without a cursor
    shipped_through      DATETIME(6)      NULL,                -- time of the newest shipped entry
    last_run_at          DATETIME(6)      NULL,
    last_success_at      DATETIME(6)      NULL,
    last_error           TEXT             NULL,
    last_error_at        DATETIME(6)      NULL,
    last_file            VARCHAR(512)     NOT NULL DEFAULT '',
    last_lines           INT UNSIGNED     NOT NULL DEFAULT 0,
    shipped_lines        BIGINT UNSIGNED  NOT NULL DEFAULT 0,
    shipped_files        BIGINT UNSIGNED  NOT NULL DEFAULT 0,
    backlog              INT UNSIGNED     NOT NULL DEFAULT 0,
    backlog_capped       BOOLEAN          NOT NULL DEFAULT FALSE,
    created_at           DATETIME(6)      NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    updated_at           DATETIME(6)      NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
    UNIQUE KEY uq_log_destinations_name (name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE log_destinations;
