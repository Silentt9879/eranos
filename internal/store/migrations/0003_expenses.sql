-- What someone paid for, in the order saved (seq). Amounts are whole sen.
--
-- idem_key is the request's Idempotency-Key, and NULL when it had none.
-- The unique index expenses_idem saves each key once in a group, and lets
-- any number of NULLs through. expenses_group is in effect on (group_id,
-- seq), for listing a group's expenses in order.
CREATE TABLE expenses (
    seq              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    id               CHAR(26) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    group_id         CHAR(26) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    description      VARCHAR(200) NOT NULL,
    amount           BIGINT NOT NULL,
    paid_by          CHAR(26) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    spent_on         DATE NOT NULL,
    created_at       DATETIME(6) NOT NULL,
    idem_key         VARBINARY(255) NULL,
    idem_fingerprint VARBINARY(255) NULL,
    PRIMARY KEY (seq),
    UNIQUE KEY expenses_id (id),
    UNIQUE KEY expenses_idem (group_id, idem_key),
    KEY expenses_group (group_id),
    CONSTRAINT fk_expenses_group FOREIGN KEY (group_id) REFERENCES tally_groups (id),
    CONSTRAINT fk_expenses_paid_by FOREIGN KEY (paid_by) REFERENCES members (id)
) DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_as_ci;
