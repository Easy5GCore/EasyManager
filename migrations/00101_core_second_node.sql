-- +goose Up
-- The second core node (control phase): the packet core is a pair, and
-- EasyManager reads and switches through whichever node serves. The adopted
-- node is core_url/core_pin; the other node's API URL is taken from the
-- cluster view, and its certificate is pinned once the user has confirmed it
-- (core_alt_pin empty until then: nothing is sent to an unconfirmed node).
ALTER TABLE clusters
    ADD COLUMN core_alt_url VARCHAR(255) NOT NULL DEFAULT '' AFTER core_pin,
    ADD COLUMN core_alt_pin VARCHAR(95)  NOT NULL DEFAULT '' AFTER core_alt_url;

-- +goose Down
ALTER TABLE clusters DROP COLUMN core_alt_pin, DROP COLUMN core_alt_url;
