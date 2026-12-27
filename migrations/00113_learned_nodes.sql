-- +goose Up
-- The nodes a product vouched for (its pair's other node, a core-named EasyDNS
-- node): base URL and certificate pin per product and letter. Kept so a restart
-- of EasyManager still reaches the active node of a pair whose claimed node is
-- now the standby. A pin is only ever stored from what the product vouched for
-- over the pinned connection of its claimed node.
CREATE TABLE learned_nodes (
    product    VARCHAR(16)  NOT NULL,
    letter     VARCHAR(1)   NOT NULL,
    base       VARCHAR(255) NOT NULL,
    pin        VARCHAR(110) NOT NULL,
    updated_at DATETIME(6)  NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    PRIMARY KEY (product, letter)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE learned_nodes;
