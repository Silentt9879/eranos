-- Expenses can be changed and deleted. version starts at 1 and goes up by
-- one with each change, and a change must name the version it was made to.
-- A deleted expense keeps its row, with deleted_at set, so that its
-- Idempotency-Key stays used and the request that added it can't add it
-- again.
ALTER TABLE expenses
    ADD COLUMN version    BIGINT NOT NULL DEFAULT 1,
    ADD COLUMN deleted_at DATETIME(6) NULL;
