-- +goose Up
-- The cluster alert engine: one row per delivery of an alert to a
-- notification channel (firing, reminder, resolved, event or a channel test),
-- and the silences. The channels, the rules and the engine's state live in
-- app_settings (alerts.*); channel secrets are in the secret store. No secret
-- is ever written here.
CREATE TABLE alert_history (
  id           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  at           DATETIME(3)   NOT NULL,
  state        VARCHAR(16)   NOT NULL,
  severity     VARCHAR(16)   NOT NULL,
  rule_id      VARCHAR(48)   NOT NULL DEFAULT '',
  cond_key     VARCHAR(255)  NOT NULL DEFAULT '',
  title        VARCHAR(255)  NOT NULL,
  detail       VARCHAR(2048) NOT NULL DEFAULT '',
  channel_id   VARCHAR(32)   NOT NULL DEFAULT '',
  channel_name VARCHAR(64)   NOT NULL DEFAULT '',
  channel_type VARCHAR(16)   NOT NULL DEFAULT '',
  ok           TINYINT(1)    NOT NULL,
  error        VARCHAR(1024) NOT NULL DEFAULT '',
  KEY alert_history_at (at),
  KEY alert_history_state (state, at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- A silence holds back every notification of the alerts it matches: the rule
-- (empty: any) and a key prefix (empty: any key of the rule), until ends_at.
CREATE TABLE alert_silences (
  id         VARCHAR(16)  NOT NULL PRIMARY KEY,
  rule_id    VARCHAR(48)  NOT NULL DEFAULT '',
  key_prefix VARCHAR(255) NOT NULL DEFAULT '',
  reason     VARCHAR(255) NOT NULL DEFAULT '',
  created_by VARCHAR(128) NOT NULL DEFAULT '',
  created_at DATETIME(3)  NOT NULL,
  ends_at    DATETIME(3)  NOT NULL,
  KEY alert_silences_ends (ends_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE alert_silences;
DROP TABLE alert_history;
