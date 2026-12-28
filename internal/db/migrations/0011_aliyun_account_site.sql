-- 阿里雲帳號站點：決定費用中心端點與 CDT 免費額度（中國站／國際站）。
ALTER TABLE aliyun_accounts ADD COLUMN site TEXT NOT NULL DEFAULT 'china';
