-- 000003_add_payment_late_fee_carryover.down.sql
ALTER TABLE payments
    DROP COLUMN IF EXISTS late_fee_carryover_amount;
