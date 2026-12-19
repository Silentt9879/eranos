-- Payments can be deleted, and keep their rows as expenses do. They are
-- never changed, so they need no version.
ALTER TABLE payments
    ADD COLUMN deleted_at DATETIME(6) NULL;
