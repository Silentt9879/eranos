-- Who shares an expense and what each owes of it, in the order given
-- (ordinal).
CREATE TABLE expense_shares (
    expense_id CHAR(26) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    ordinal    SMALLINT UNSIGNED NOT NULL,
    member_id  CHAR(26) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    amount     BIGINT NOT NULL,
    PRIMARY KEY (expense_id, ordinal),
    CONSTRAINT fk_expense_shares_expense FOREIGN KEY (expense_id) REFERENCES expenses (id),
    CONSTRAINT fk_expense_shares_member FOREIGN KEY (member_id) REFERENCES members (id)
) DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_as_ci;
