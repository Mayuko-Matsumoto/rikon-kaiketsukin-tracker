-- 000002_add_payment_appropriation_columns.up.sql
-- 一部入金承認時の法定充当内訳（遅延損害金充当額・元本充当額）を永続化し、
-- 後続の延滞日数経過時に既払元本へ遅延損害金が二重計上されないようにする。

ALTER TABLE payments
    ADD COLUMN late_fee_paid_amount BIGINT NOT NULL DEFAULT 0 CHECK (late_fee_paid_amount >= 0),
    ADD COLUMN principal_paid_amount BIGINT NOT NULL DEFAULT 0 CHECK (principal_paid_amount >= 0),
    ADD CONSTRAINT chk_payments_appropriation_sum CHECK (late_fee_paid_amount + principal_paid_amount <= paid_amount);
