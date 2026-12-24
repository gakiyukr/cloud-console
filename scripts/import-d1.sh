#!/usr/bin/env bash
# 將 wrangler d1 export 的 SQL 匯入新的 SQLite 資料庫。
# 用法：scripts/import-d1.sh <backup.sql> [db-path]
# 注意：匯入後必須使用與舊 Worker 相同的 CREDENTIAL_ENCRYPTION_KEY，
#       否則既有 AWS/OCI 憑證密文無法解密。
set -euo pipefail

if [ $# -lt 1 ]; then
  echo "用法: $0 <backup.sql> [db-path]" >&2
  exit 2
fi

sql_file=$1
db_path=${2:-data/cloud-console.db}

[ -r "$sql_file" ] || { echo "找不到 SQL 檔: $sql_file" >&2; exit 1; }
command -v sqlite3 >/dev/null 2>&1 || { echo "需要 sqlite3 CLI" >&2; exit 1; }

if [ -e "$db_path" ]; then
  echo "拒絕覆蓋既有資料庫: $db_path（請先移走或指定新路徑）" >&2
  exit 1
fi

mkdir -p "$(dirname "$db_path")"
sqlite3 "$db_path" < "$sql_file"
chmod 600 "$db_path"

echo "已匯入 $sql_file → $db_path"
echo "請確認 CREDENTIAL_ENCRYPTION_KEY 與舊 Worker 相同，否則憑證無法解密。"
