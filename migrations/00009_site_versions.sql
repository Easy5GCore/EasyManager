-- +goose Up
-- Deployed-configuration history: one row per IMS or PSTN deployment,
-- service-address change, snapshot taken before a change, and rollback.
-- site is the deployed IMS site (carrier passwords are never in it; they
-- live in the secret store); files is the rendered-files manifest with the
-- content as deployed, secrets as «secret:…» placeholders; units is the
-- services' state; firewall is the EasyManager ruleset in force. secret_ref
-- names a secret-store entry with secret values the files needed that the
-- store didn't hold (rare; empty otherwise).
CREATE TABLE site_versions (
  id          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  created_at  DATETIME(6)     NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  source      VARCHAR(32)     NOT NULL,
  job_id      BIGINT UNSIGNED NULL,
  actor_id    BIGINT UNSIGNED NULL,
  actor_name  VARCHAR(128)    NOT NULL DEFAULT '',
  summary     VARCHAR(512)    NOT NULL DEFAULT '',
  site        LONGTEXT        NOT NULL,
  files       LONGTEXT        NOT NULL,
  units       LONGTEXT        NOT NULL,
  firewall    LONGTEXT        NULL,
  secret_ref  VARCHAR(128)    NOT NULL DEFAULT '',
  KEY site_versions_created (created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE site_versions;
