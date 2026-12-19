-- The browsers that remind someone: Web Push subscriptions, in the order
-- subscribed (seq). An endpoint is a URL of up to 2048 characters, too long
-- for an index, so its SHA-256 (endpoint_hash) is indexed instead. One
-- browser may remind several people, in several groups.
CREATE TABLE subscriptions (
    seq           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    group_id      CHAR(26) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    member_id     CHAR(26) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    endpoint      VARCHAR(2048) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    endpoint_hash BINARY(32) NOT NULL,
    p256dh        VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    auth          VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    created_at    DATETIME(6) NOT NULL,
    PRIMARY KEY (seq),
    UNIQUE KEY subscriptions_member (member_id, endpoint_hash),
    KEY subscriptions_endpoint (endpoint_hash),
    KEY subscriptions_group (group_id),
    CONSTRAINT fk_subscriptions_group FOREIGN KEY (group_id) REFERENCES expense_groups (id),
    CONSTRAINT fk_subscriptions_member FOREIGN KEY (member_id) REFERENCES members (id)
) DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_as_ci
