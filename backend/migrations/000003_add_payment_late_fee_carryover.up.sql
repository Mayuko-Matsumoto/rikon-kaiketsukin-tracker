-- 000003_add_payment_late_fee_carryover.up.sql
-- 一部入金承認時に未払遅延損害金が全額充当されなかった場合の繰越残額を永続化し、
-- 後続の日数経過や再承認時に未払遅延損害金が消失しないようにする。

ALTER TABLE payments
    ADD COLUMN late_fee_carryover_amount BIGINT NOT NULL DEFAULT 0 CHECK (late_fee_carryover_amount >= 0);
