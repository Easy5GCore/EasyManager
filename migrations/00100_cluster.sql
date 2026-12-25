-- +goose Up
-- The cluster EasyManager holds (architecture §3): one cluster in this
-- version, its pairs (core, ims, epdg, dns) and their nodes, as adopted from
-- the packet core and kept current by reading the core's cluster view. The
-- core's API token is a secret (secrets table, core_token_ref names it);
-- the core's certificate is pinned (core_pin).

CREATE TABLE clusters (
    id             BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    name           VARCHAR(128) NOT NULL,
    mode           VARCHAR(8)   NOT NULL DEFAULT 'l3',      -- l3 | l2
    created_at     DATETIME(6)  NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    adopted_at     DATETIME(6)  NULL,
    adopted_from   VARCHAR(255) NOT NULL DEFAULT '',        -- the core's API URL at adoption
    owner_state    VARCHAR(16)  NOT NULL DEFAULT 'adopted', -- adopted (read-only); owned comes later
    core_url       VARCHAR(255) NOT NULL,                   -- https://host:port the core is read through
    core_pin       VARCHAR(95)  NOT NULL,                   -- SHA-256 of its certificate, AB:CD:...
    core_token_ref VARCHAR(128) NOT NULL,                   -- the secret holding the core's API token
    -- One cluster in this version: the constant column makes a second row
    -- fail.
    singleton      TINYINT      NOT NULL DEFAULT 1,
    UNIQUE KEY uq_clusters_singleton (singleton)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- The cluster's addressing plan (MGMT, transit, OSPF area, a service /24 per
-- product, PLMNs, IMS domains), versioned: a stub until EasyManager deploys
-- clusters.
CREATE TABLE site (
    cluster_id BIGINT UNSIGNED NOT NULL PRIMARY KEY,
    plan       JSON         NOT NULL,
    updated_at DATETIME(6)  NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
    CONSTRAINT fk_site_cluster FOREIGN KEY (cluster_id) REFERENCES clusters (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE pairs (
    id         BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    cluster_id BIGINT UNSIGNED NOT NULL,
    kind       VARCHAR(8)   NOT NULL,                       -- core | ims | epdg | dns
    product    VARCHAR(64)  NOT NULL DEFAULT '',
    name       VARCHAR(128) NOT NULL DEFAULT '',
    state      VARCHAR(16)  NOT NULL DEFAULT 'unknown',     -- ok | degraded | down | unknown | absent
    paired     BOOLEAN      NOT NULL DEFAULT FALSE,
    active     VARCHAR(1)   NOT NULL DEFAULT '',            -- '' | a | b
    degraded   BOOLEAN      NOT NULL DEFAULT FALSE,
    updated_at DATETIME(6)  NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    UNIQUE KEY uq_pairs_kind (cluster_id, kind),
    CONSTRAINT fk_pairs_cluster FOREIGN KEY (cluster_id) REFERENCES clusters (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE nodes (
    id               BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    pair_id          BIGINT UNSIGNED NOT NULL,
    letter           VARCHAR(1)   NOT NULL,                 -- a | b
    hostname         VARCHAR(253) NOT NULL DEFAULT '',
    mgmt_address     VARCHAR(45)  NOT NULL DEFAULT '',
    transit_address  VARCHAR(45)  NOT NULL DEFAULT '',
    loopback_address VARCHAR(45)  NOT NULL DEFAULT '',
    link_address     VARCHAR(45)  NOT NULL DEFAULT '',
    version          VARCHAR(128) NOT NULL DEFAULT '',
    role             VARCHAR(16)  NOT NULL DEFAULT 'unknown',
    api_url          VARCHAR(255) NOT NULL DEFAULT '',
    cert_pin         VARCHAR(95)  NOT NULL DEFAULT '',      -- SHA-256 of its API certificate, once confirmed
    last_seen        DATETIME(6)  NULL,
    updated_at       DATETIME(6)  NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    UNIQUE KEY uq_nodes_letter (pair_id, letter),
    CONSTRAINT fk_nodes_pair FOREIGN KEY (pair_id) REFERENCES pairs (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE nodes;
DROP TABLE pairs;
DROP TABLE site;
DROP TABLE clusters;
