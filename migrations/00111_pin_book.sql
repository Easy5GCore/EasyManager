-- +goose Up
-- What EasyManager knows of each pinned node's TLS key. A pin is made from a
-- certificate fingerprint (the owner code or the user's confirmation); the
-- first good connection teaches the key (SPKI), which survives the nodes'
-- automatic renewals; a staged next key is accepted next to it until the
-- node serves it. pin is the stored fingerprint, the key of the row.
CREATE TABLE pin_book (
    pin              VARCHAR(110) NOT NULL PRIMARY KEY,
    fingerprint      VARCHAR(110) NOT NULL DEFAULT '',   -- the leaf last seen
    spki             VARCHAR(110) NOT NULL DEFAULT '',
    next_spki        VARCHAR(110) NOT NULL DEFAULT '',
    next_fingerprint VARCHAR(110) NOT NULL DEFAULT '',
    next_since       DATETIME(6)  NULL,
    updated_at       DATETIME(6)  NOT NULL DEFAULT CURRENT_TIMESTAMP(6)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE pin_book;
