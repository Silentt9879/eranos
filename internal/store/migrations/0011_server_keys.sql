-- Keys that the servers share, made by the first to need one: such as the
-- key that signs push messages.
CREATE TABLE server_keys (
    name       VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    value      VARBINARY(1024) NOT NULL,
    created_at DATETIME(6) NOT NULL,
    PRIMARY KEY (name)
) DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_as_ci
