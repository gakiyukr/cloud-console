// 同名資源的 select 標籤補辨識尾碼。
// 雲端清單（OCI 執行個體、VCN、映像、compartment…）經常出現同名的多筆資料，
// 名稱-only 的下拉會變成數個無法分辨的選項（同 Lightsail Blueprint 版本缺失問題）；
// 此 helper 只在清單內真的有重複時附加尾碼，平常保持乾淨。

export interface SelectOptionLike {
  value: string
  label: string
}

/**
 * 對 select 選項去重：label 在清單內重複出現的選項附加 `suffixOf` 產生的尾碼。
 * 例：兩台都叫 "web" 的執行個體 → "web（…ocid 尾 8 碼）"。
 */
export function withDuplicateSuffix<T extends SelectOptionLike>(
  options: T[],
  suffixOf: (option: T) => string,
): T[] {
  const counts = new Map<string, number>();
  for (const option of options) {
    counts.set(option.label, (counts.get(option.label) ?? 0) + 1);
  }
  return options.map(option =>
    (counts.get(option.label) ?? 0) > 1
      ? { ...option, label: `${option.label}（${suffixOf(option)}）` }
      : option,
  );
}

/** OCID／長 ID 的尾碼（供 suffixOf 使用）：…abc12345 */
export function idTail(id: string, length = 8): string {
  return `…${id.slice(-length)}`;
}
