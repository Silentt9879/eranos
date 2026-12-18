-- A group sharing costs, such as a household or a trip. Its ID is the
-- secret in its link. The table isn't called "groups", which is a reserved
-- word in MySQL 8.
--
-- What holds for every table:
-- * IDs are compared exactly (utf8mb4_bin), and are in the same character
--   set as the text a request sends, so comparing one never fails.
-- * Text is utf8mb4, which holds every character, emoji included. It is
--   compared ignoring case but not accents (utf8mb4_0900_as_ci), like
--   strings.EqualFold in the memory store: Ali and ALI are one name, Zoe
--   and Zoë are two.
-- * Times are DATETIME(6) in UTC, to the microsecond.
CREATE TABLE tally_groups (
    id         CHAR(26) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    name       VARCHAR(60) NOT NULL,
    created_at DATETIME(6) NOT NULL,
    PRIMARY KEY (id)
) DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_as_ci;
