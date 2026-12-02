-- 000001_init_schema.up.sql
-- docs/design.md 1.2章に基づく初期スキーマ作成（PostgreSQL 16+）

CREATE TABLE contracts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    title VARCHAR(255) NOT NULL,
    total_amount BIGINT NOT NULL CHECK (total_amount > 0),
    monthly_amount BIGINT NOT NULL CHECK (monthly_amount > 0),
    late_fee_rate NUMERIC(5, 4) NOT NULL DEFAULT 0.1460 CHECK (late_fee_rate >= 0 AND late_fee_rate <= 1),
    total_installments INT NOT NULL CHECK (total_installments > 0),
    start_date DATE NOT NULL,
    line_user_id VARCHAR(128),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE payments (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    contract_id UUID NOT NULL REFERENCES contracts(id) ON DELETE CASCADE,
    installment_number INT NOT NULL CHECK (installment_number > 0),
    target_year INT NOT NULL CHECK (target_year >= 1),
    target_month INT NOT NULL CHECK (target_month BETWEEN 1 AND 12),
    payday DATE NOT NULL,
    legal_due_date DATE NOT NULL,
    expected_amount BIGINT NOT NULL CHECK (expected_amount > 0),
    paid_amount BIGINT NOT NULL DEFAULT 0 CHECK (paid_amount >= 0),
    status VARCHAR(32) NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'REPORTED', 'PAID', 'OVERDUE')),
    report_note TEXT,
    reported_at TIMESTAMPTZ,
    approved_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    CONSTRAINT uq_payments_contract_year_month UNIQUE (contract_id, target_year, target_month),
    CONSTRAINT uq_payments_contract_installment UNIQUE (contract_id, installment_number),
    CONSTRAINT chk_payments_payday_lte_legal_due_date CHECK (payday <= legal_due_date)
);

CREATE INDEX idx_payments_status_legal_due_date ON payments (status, legal_due_date);
CREATE INDEX idx_payments_status_payday ON payments (status, payday);

CREATE TABLE notification_logs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    payment_id UUID NOT NULL REFERENCES payments(id) ON DELETE CASCADE,
    notified_date DATE NOT NULL,
    notification_type VARCHAR(32) NOT NULL CHECK (notification_type IN ('PAYDAY_REMIND', 'DUE_TODAY', 'OVERDUE_REMIND')),
    delivery_status VARCHAR(32) NOT NULL DEFAULT 'PENDING' CHECK (delivery_status IN ('PENDING', 'SENT', 'FAILED', 'UNKNOWN')),
    line_retry_key UUID NOT NULL DEFAULT gen_random_uuid(),
    retry_count INT NOT NULL DEFAULT 0 CHECK (retry_count >= 0),
    message_body TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    CONSTRAINT uq_notification_logs_payment_date_type UNIQUE (payment_id, notified_date, notification_type),
    CONSTRAINT uq_notification_logs_line_retry_key UNIQUE (line_retry_key)
);

CREATE INDEX idx_notification_logs_delivery_status ON notification_logs (delivery_status, notification_type, notified_date);
