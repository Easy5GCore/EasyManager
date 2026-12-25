-- +goose Up
-- Durable jobs (wizards/workflows) and the configuration engine's
-- revisions and drafts (ADR-0014).

CREATE TABLE jobs (
    id          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    kind        VARCHAR(64)     NOT NULL,
    title       VARCHAR(255)    NOT NULL DEFAULT '',
    status      VARCHAR(16)     NOT NULL, -- pending|running|succeeded|failed|rolled_back|partial|cancelled
    created_by  BIGINT UNSIGNED NULL,
    input       JSON            NULL,
    result      JSON            NULL,
    error       TEXT            NULL,
    progress    TINYINT UNSIGNED NOT NULL DEFAULT 0,
    created_at  DATETIME(6)     NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    started_at  DATETIME(6)     NULL,
    finished_at DATETIME(6)     NULL,
    KEY ix_jobs_status (status),
    KEY ix_jobs_created (created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE job_steps (
    job_id      BIGINT UNSIGNED NOT NULL,
    seq         INT             NOT NULL,
    name        VARCHAR(128)    NOT NULL,
    status      VARCHAR(16)     NOT NULL, -- pending|running|succeeded|failed|skipped|compensated|compensation_failed
    detail      TEXT            NULL,
    error       TEXT            NULL,
    started_at  DATETIME(6)     NULL,
    finished_at DATETIME(6)     NULL,
    PRIMARY KEY (job_id, seq),
    CONSTRAINT fk_steps_job FOREIGN KEY (job_id) REFERENCES jobs(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- One row per committed version of a managed file. Content holds secret
-- placeholders («secret:name»), never secret values.
CREATE TABLE config_revisions (
    id          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    component   VARCHAR(64)     NOT NULL,
    path        VARCHAR(512)    NOT NULL,
    content     MEDIUMTEXT      NOT NULL,
    sha256      CHAR(64)        NOT NULL, -- of content (secrets masked)
    raw_sha256  CHAR(64)        NOT NULL DEFAULT '', -- of the live file as written (secrets in place)
    source      VARCHAR(16)     NOT NULL, -- easymanager|external|upgrade|base|restore|initial
    change_id   BIGINT UNSIGNED NULL,     -- groups files committed together
    author_id   BIGINT UNSIGNED NULL,
    author_name VARCHAR(128)    NOT NULL DEFAULT '',
    reason      VARCHAR(512)    NOT NULL DEFAULT '',
    created_at  DATETIME(6)     NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    KEY ix_rev_file (component, path, id),
    KEY ix_rev_change (change_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- A committed change set (one review/apply of one component).
CREATE TABLE config_changes (
    id          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    component   VARCHAR(64)     NOT NULL,
    status      VARCHAR(16)     NOT NULL, -- applied|rolled_back|failed
    author_id   BIGINT UNSIGNED NULL,
    author_name VARCHAR(128)    NOT NULL DEFAULT '',
    reason      VARCHAR(512)    NOT NULL DEFAULT '',
    job_id      BIGINT UNSIGNED NULL,
    created_at  DATETIME(6)     NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    KEY ix_changes_component (component, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- The shared draft per component: both GUI view and Advanced mode edit it.
CREATE TABLE config_drafts (
    component   VARCHAR(64)     NOT NULL PRIMARY KEY,
    files       JSON            NOT NULL, -- {"path": {"content": "...", "base_revision": 12}}
    updated_by  BIGINT UNSIGNED NULL,
    updated_at  DATETIME(6)     NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE config_drafts;
DROP TABLE config_changes;
DROP TABLE config_revisions;
DROP TABLE job_steps;
DROP TABLE jobs;
