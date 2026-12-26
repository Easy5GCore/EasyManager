-- +goose Up
-- Claim at birth: the owner preseeds EasyManager made for nodes it is about to
-- create (EasyCore-HA ownerclaim preseed mode). The one-time secret S the
-- node's verifier belongs to, and the setup token whose hash the seed carries,
-- are secrets (secrets table, sealed under the KEK); this row says which node
-- to claim and until when. A row ends when the claim succeeds, when it
-- expires or when it is dropped.
CREATE TABLE preseeds (
    product    VARCHAR(8)   NOT NULL PRIMARY KEY,         -- core | ims | dns | epdg-a | epdg-b
    node_url   VARCHAR(255) NOT NULL,                     -- https://host:port the node will serve
    created_at DATETIME(6)  NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    not_after  DATETIME(6)  NOT NULL,
    state      VARCHAR(16)  NOT NULL DEFAULT 'pending',   -- pending | expired
    last_error VARCHAR(255) NOT NULL DEFAULT '',
    last_try   DATETIME(6)  NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE preseeds;
