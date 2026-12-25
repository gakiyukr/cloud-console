-- operation_log 納入阿里雲守護的開關機紀錄。
ALTER TABLE operation_log ADD COLUMN aliyun_account_id INTEGER REFERENCES aliyun_accounts(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_operation_log_aliyun_account_id ON operation_log (aliyun_account_id, id DESC);
