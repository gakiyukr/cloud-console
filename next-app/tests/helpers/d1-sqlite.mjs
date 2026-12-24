// 測試專用的 D1 相容層：以 Node 24 內建 node:sqlite 執行真實 SQL。
// 讓 oidc-sso / emergency-login 測試能驗證真正的 DELETE...RETURNING、
// UPDATE...WHERE...RETURNING、batch 交易與併發單次消費，而非只靠假 mock。
import { DatabaseSync } from "node:sqlite";

function wrapStatement(db, sql, stmt, args) {
  function execute() {
    if (/RETURNING\b/i.test(sql)) {
      const rows = stmt.all(...args);
      return { rows, changes: rows.length, lastId: 0 };
    }
    if (/^\s*(SELECT|PRAGMA|WITH)\b/i.test(sql)) {
      const rows = stmt.all(...args);
      return { rows, changes: 0, lastId: 0 };
    }
    const result = stmt.run(...args);
    return {
      rows: [],
      changes: Number(result.changes ?? 0),
      lastId: Number(result.lastInsertRowid ?? 0),
    };
  }

  return {
    bind(...nextArgs) {
      return wrapStatement(db, sql, stmt, nextArgs);
    },
    async first() {
      return execute().rows[0] ?? null;
    },
    async all() {
      const result = execute();
      return { results: result.rows, success: true, meta: { changes: result.changes } };
    },
    async run() {
      const result = execute();
      return { success: true, meta: { changes: result.changes, last_row_id: result.lastId } };
    },
    __execute() {
      const result = execute();
      return { success: true, results: result.rows, meta: { changes: result.changes, last_row_id: result.lastId } };
    },
  };
}

/**
 * 建立記憶體 SQLite 並套用 migrations，回傳 D1 介面的物件。
 * @param {string[]} migrations migration SQL 內容（依序 exec）
 */
export function createTestD1(migrations = []) {
  const raw = new DatabaseSync(":memory:");
  for (const sql of migrations) {
    raw.exec(sql);
  }

  return {
    __raw: raw,
    prepare(sql) {
      return wrapStatement(raw, sql, raw.prepare(sql), []);
    },
    async batch(statements) {
      raw.exec("BEGIN");
      try {
        const results = statements.map(statement => statement.__execute());
        raw.exec("COMMIT");
        return results;
      } catch (error) {
        raw.exec("ROLLBACK");
        throw error;
      }
    },
    exec(sql) {
      raw.exec(sql);
    },
  };
}

/** 從 Set-Cookie 標頭陣列取出指定名稱的 cookie 值（測試用）。 */
export function findCookie(setCookies, name) {
  for (const cookie of setCookies) {
    const [pair] = cookie.split(";");
    const index = pair.indexOf("=");
    if (index > 0 && pair.slice(0, index) === name) {
      return decodeURIComponent(pair.slice(index + 1));
    }
  }
  return null;
}

/** 解析 Response 的 Set-Cookie（Headers.getSetCookie 在 Node 20+ 可用）。 */
export function getSetCookies(response) {
  if (typeof response.headers.getSetCookie === "function") {
    return response.headers.getSetCookie();
  }
  const single = response.headers.get("set-cookie");
  return single ? [single] : [];
}
