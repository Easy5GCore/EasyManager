-- +goose Up
-- Detailed job logs: every job keeps an ordered event log (commands run,
-- services controlled, databases provisioned, files written, warnings,
-- errors) and the configuration files it changed, before and after, with
-- secrets as «secret:NAME» placeholders. Bounded per job; only the newest
-- jobs keep their details (older ones are marked details_pruned).

ALTER TABLE jobs
    ADD COLUMN trigger_desc   VARCHAR(255) NOT NULL DEFAULT '' AFTER created_by,
    ADD COLUMN summary        VARCHAR(512) NOT NULL DEFAULT '' AFTER progress,
    ADD COLUMN stats          JSON         NULL AFTER summary,
    ADD COLUMN details_pruned BOOLEAN      NOT NULL DEFAULT FALSE AFTER stats;

CREATE TABLE job_events (
    id       BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    job_id   BIGINT UNSIGNED NOT NULL,
    seq      INT             NOT NULL, -- step index; -1 for job-level events
    phase    VARCHAR(8)      NOT NULL DEFAULT '', -- '' or 'undo' (rollback)
    ts       DATETIME(6)     NOT NULL,
    kind     VARCHAR(16)     NOT NULL, -- step|info|command|service|database|file|read|secret|warning|error
    level    VARCHAR(8)      NOT NULL, -- debug|info|warn|error
    message  TEXT            NOT NULL,
    body     JSON            NOT NULL, -- the whole event (command, output, unit, path, hashes, ...)
    KEY ix_job_events (job_id, id),
    CONSTRAINT fk_job_events_job FOREIGN KEY (job_id) REFERENCES jobs(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- One row per configuration file a job wrote, removed or left unchanged.
-- Content is masked (secret placeholders), never secret values.
CREATE TABLE job_files (
    id             BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    job_id         BIGINT UNSIGNED NOT NULL,
    seq            INT             NOT NULL,
    phase          VARCHAR(8)      NOT NULL DEFAULT '',
    ts             DATETIME(6)     NOT NULL,
    component      VARCHAR(64)     NOT NULL DEFAULT '',
    path           VARCHAR(512)    NOT NULL,
    action         VARCHAR(16)     NOT NULL, -- created|modified|removed|unchanged
    language       VARCHAR(32)     NOT NULL DEFAULT 'plaintext',
    added          INT             NOT NULL DEFAULT 0,
    removed        INT             NOT NULL DEFAULT 0,
    sha_before     CHAR(64)        NOT NULL DEFAULT '',
    sha_after      CHAR(64)        NOT NULL DEFAULT '',
    size_before    BIGINT          NULL,
    size_after     BIGINT          NULL,
    mode           VARCHAR(8)      NOT NULL DEFAULT '',
    owner          VARCHAR(130)    NOT NULL DEFAULT '',
    content_kept   BOOLEAN         NOT NULL DEFAULT FALSE,
    note           VARCHAR(512)    NOT NULL DEFAULT '',
    reverted       BOOLEAN         NOT NULL DEFAULT FALSE, -- restored by the job's rollback
    before_content MEDIUMTEXT      NULL,
    after_content  MEDIUMTEXT      NULL,
    KEY ix_job_files (job_id, id),
    CONSTRAINT fk_job_files_job FOREIGN KEY (job_id) REFERENCES jobs(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE job_files;
DROP TABLE job_events;
ALTER TABLE jobs
    DROP COLUMN details_pruned,
    DROP COLUMN stats,
    DROP COLUMN summary,
    DROP COLUMN trigger_desc;
