-- 000004_add_notification_log_lease_and_retry_expiry.up.sql
-- notification_logs にリトライキー発行時刻（24時間有効期限判定用）と
-- PENDING 予約の所有権・リース期限を追加し、終了ワーカー残留予約の安全な回復と
-- 24時間超過 UNKNOWN の誤再送防止を実現する。

ALTER TABLE notification_logs
    ADD COLUMN retry_key_issued_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    ADD COLUMN lease_owner UUID,
    ADD COLUMN lease_expires_at TIMESTAMPTZ;

CREATE INDEX idx_notification_logs_pending_lease
    ON notification_logs (delivery_status, lease_expires_at)
    WHERE delivery_status = 'PENDING';
