-- Money one member paid another to settle up, in the order saved (seq).
-- Idempotency keys work as in expenses. The columns aren't called "from"
-- and "to", which are reserved words.
CREATE TABLE payments (
    seq              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    id               CHAR(26) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    group_id         CHAR(26) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    from_member      CHAR(26) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    to_member        CHAR(26) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    amount           BIGINT NOT NULL,
    paid_on          DATE NOT NULL,
    created_at       DATETIME(6) NOT NULL,
    idem_key         VARBINARY(255) NULL,
    idem_fingerprint VARBINARY(255) NULL,
    PRIMARY KEY (seq),
    UNIQUE KEY payments_id (id),
    UNIQUE KEY payments_idem (group_id, idem_key),
    KEY payments_group (group_id),
    CONSTRAINT fk_payments_group FOREIGN KEY (group_id) REFERENCES tally_groups (id),
    CONSTRAINT fk_payments_from FOREIGN KEY (from_member) REFERENCES members (id),
    CONSTRAINT fk_payments_to FOREIGN KEY (to_member) REFERENCES members (id)
) DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_as_ci;
