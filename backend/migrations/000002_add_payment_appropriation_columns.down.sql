-- 000002_add_payment_appropriation_columns.down.sql

ALTER TABLE payments
    DROP CONSTRAINT IF EXISTS chk_payments_appropriation_sum,
    DROP COLUMN IF EXISTS principal_paid_amount,
    DROP COLUMN IF EXISTS late_fee_paid_amount;
