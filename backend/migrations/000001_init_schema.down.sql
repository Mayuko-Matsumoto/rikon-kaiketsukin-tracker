-- 000001_init_schema.down.sql
-- 外部キー依存の逆順（子テーブル -> 親テーブル）で安全にロールバック

DROP TABLE IF EXISTS notification_logs;
DROP TABLE IF EXISTS payments;
DROP TABLE IF EXISTS contracts;
