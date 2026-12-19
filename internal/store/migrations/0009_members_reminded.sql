-- When each person was last reminded that they owe money, so that they're
-- reminded at most once a week. NULL if never.
ALTER TABLE members ADD COLUMN reminded_at DATETIME(6) NULL
