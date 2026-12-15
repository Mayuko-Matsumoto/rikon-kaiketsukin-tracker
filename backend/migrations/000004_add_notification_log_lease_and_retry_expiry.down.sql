-- 000004_add_notification_log_lease_and_retry_expiry.down.sql
DROP INDEX IF EXISTS idx_notification_logs_pending_lease;

ALTER TABLE notification_logs
    DROP COLUMN IF EXISTS lease_expires_at,
    DROP COLUMN IF EXISTS lease_owner,
    DROP COLUMN IF EXISTS retry_key_issued_at;
