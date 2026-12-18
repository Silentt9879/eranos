-- The people in a group, in the order they joined (seq). No two people in
-- a group share a name, ignoring case (members_name).
CREATE TABLE members (
    seq      BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    id       CHAR(26) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    group_id CHAR(26) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    name     VARCHAR(40) COLLATE utf8mb4_0900_as_ci NOT NULL,
    PRIMARY KEY (seq),
    UNIQUE KEY members_id (id),
    UNIQUE KEY members_name (group_id, name),
    CONSTRAINT fk_members_group FOREIGN KEY (group_id) REFERENCES tally_groups (id)
) DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_as_ci;
