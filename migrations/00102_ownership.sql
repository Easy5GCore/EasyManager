-- +goose Up
-- Ownership (P3): the products EasyManager has claimed with their owner
-- codes (core and ims; EasyDNS stays owned by the core, the ePDG is
-- controlled through it). The owner token is a secret (secrets table,
-- token_ref names it); the claimed node's certificate is pinned. record_hash
-- is the hash of the last owner record the product accepted (EasyManager
-- sends it again when its version or address changes).
CREATE TABLE ownerships (
    product      VARCHAR(8)   NOT NULL PRIMARY KEY,         -- core | ims
    token_ref    VARCHAR(128) NOT NULL,
    token_prefix VARCHAR(64)  NOT NULL DEFAULT '',
    account      VARCHAR(128) NOT NULL DEFAULT '',
    node_url     VARCHAR(255) NOT NULL,                     -- https://host:port the code named
    node_pin     VARCHAR(95)  NOT NULL,
    claimed_at   DATETIME(6)  NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    record_hash  VARCHAR(64)  NOT NULL DEFAULT '',
    record_at    DATETIME(6)  NULL,
    record_error VARCHAR(255) NOT NULL DEFAULT ''
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE ownerships;
