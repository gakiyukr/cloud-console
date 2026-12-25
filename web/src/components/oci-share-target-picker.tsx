'use client'

// 分享連結的 OCI 執行個體選擇器：依「OCI 帳號 → Region → 執行個體快取」
// 逐層載入，讓管理員勾選要綁定到分享連結的 OCI 執行個體。
// 受控元件：不直接修改上層狀態，透過 selected／onChange 回報。
import { useCallback, useEffect, useRef, useState } from "react";
import { Loader2, X } from "lucide-react";
import { Checkbox } from "@/components/ui/checkbox";
import { CustomSelect } from "@/components/ui/select";
import { ociRegionLabel } from "@/lib/oci-regions";
import { readError, readJson } from "@/lib/api-client";

export interface OciShareTarget {
  accountId: number
  region: string
  instanceId: string
  displayName: string
}

interface OciAccountOption {
  id: number
  name: string
  enabled: boolean
  isDefault?: boolean
}

interface OciInstanceOption {
  id: string
  displayName: string
  lifecycleState: string
  region: string
}

function targetKey(target: Pick<OciShareTarget, "accountId" | "region" | "instanceId">) {
  return `${target.accountId}|${target.region}|${target.instanceId}`;
}

export function OciShareTargetPicker({
  selected,
  onChange,
}: {
  selected: OciShareTarget[]
  onChange: (next: OciShareTarget[]) => void
}) {
  const [accounts, setAccounts] = useState<OciAccountOption[]>([]);
  const [accountId, setAccountId] = useState("");
  const [regions, setRegions] = useState<string[]>([]);
  const [region, setRegion] = useState("");
  const [instances, setInstances] = useState<OciInstanceOption[]>([]);
  const [loadingAccounts, setLoadingAccounts] = useState(true);
  const [loadingRegions, setLoadingRegions] = useState(false);
  const [loadingInstances, setLoadingInstances] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const regionSeq = useRef(0);
  const instanceSeq = useRef(0);

  const loadInstances = useCallback(async (targetAccountId: string, targetRegion: string) => {
    const seq = ++instanceSeq.current;
    setInstances([]);
    if (!targetAccountId || !targetRegion) return;
    setLoadingInstances(true);
    try {
      const query = new URLSearchParams({ account_id: targetAccountId, region: targetRegion });
      const response = await fetch(`/api/instances?${query.toString()}`);
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ instances?: OciInstanceOption[] }>(response);
      if (seq !== instanceSeq.current) return;
      setInstances(Array.isArray(payload.instances) ? payload.instances : []);
    } catch (loadError) {
      if (seq !== instanceSeq.current) return;
      setError(loadError instanceof Error ? loadError.message : "載入 OCI 執行個體失敗");
    } finally {
      if (seq === instanceSeq.current) setLoadingInstances(false);
    }
  }, []);

  const loadRegions = useCallback(async (targetAccountId: string) => {
    const seq = ++regionSeq.current;
    setRegions([]);
    setRegion("");
    setInstances([]);
    if (!targetAccountId) return;
    setLoadingRegions(true);
    try {
      const response = await fetch(`/api/oci-accounts/${targetAccountId}/regions`);
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ regions?: Array<{ region: string; status?: string } | string> }>(response);
      if (seq !== regionSeq.current) return;
      const raw = payload.regions || [];
      const allRegions = raw
        .map(item => (typeof item === "string" ? item : item.region))
        .filter(Boolean);
      const readyRegions = raw
        .filter(item => typeof item !== "string" && item.status === "READY")
        .map(item => (typeof item === "string" ? item : item.region))
        .filter(Boolean);
      const list = readyRegions.length > 0 ? readyRegions : allRegions;
      setRegions(list);
      const firstRegion = list[0] || "";
      setRegion(firstRegion);
      if (firstRegion) await loadInstances(targetAccountId, firstRegion);
    } catch (loadError) {
      if (seq !== regionSeq.current) return;
      setError(loadError instanceof Error ? loadError.message : "載入 OCI 區域失敗");
    } finally {
      if (seq === regionSeq.current) setLoadingRegions(false);
    }
  }, [loadInstances]);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      setLoadingAccounts(true);
      try {
        const response = await fetch("/api/oci-accounts");
        if (!response.ok) throw new Error(await readError(response));
        const payload = await readJson<{ accounts?: OciAccountOption[] }>(response);
        if (cancelled) return;
        const enabled = (payload.accounts || []).filter(account => account.enabled);
        setAccounts(enabled);
        const preferred = enabled.find(account => account.isDefault) || enabled[0];
        if (preferred) {
          const value = String(preferred.id);
          setAccountId(value);
          await loadRegions(value);
        }
      } catch (loadError) {
        if (!cancelled) setError(loadError instanceof Error ? loadError.message : "載入 OCI 帳號失敗");
      } finally {
        if (!cancelled) setLoadingAccounts(false);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [loadRegions]);

  function handleAccountChange(value: string) {
    setError(null);
    setAccountId(value);
    void loadRegions(value);
  }

  function handleRegionChange(value: string) {
    setError(null);
    setRegion(value);
    void loadInstances(accountId, value);
  }

  function toggleInstance(instance: OciInstanceOption) {
    const target: OciShareTarget = {
      accountId: Number(accountId),
      region,
      instanceId: instance.id,
      displayName: instance.displayName || instance.id,
    };
    const key = targetKey(target);
    if (selected.some(item => targetKey(item) === key)) {
      onChange(selected.filter(item => targetKey(item) !== key));
    } else {
      onChange([...selected, target]);
    }
  }

  const selectedKeys = new Set(selected.map(targetKey));
  const accountOptions = accounts.map(account => ({ value: String(account.id), label: account.name }));
  const regionOptions = regions.map(item => ({ value: item, label: ociRegionLabel(item) }));

  return (
    <div className="grid gap-2">
      <span className="text-sm font-medium">OCI 執行個體（選填）</span>
      {error ? <p className="text-xs text-danger">{error}</p> : null}
      {loadingAccounts ? (
        <p className="text-xs text-muted">載入 OCI 帳號中…</p>
      ) : accounts.length === 0 ? (
        <p className="text-xs text-muted">沒有可用的 OCI 帳號；可到「帳號管理」新增。</p>
      ) : (
        <>
          <div className="grid grid-cols-2 gap-2">
            <div className="grid gap-1">
              <label htmlFor="oci-share-account" className="text-xs text-muted">OCI 帳號</label>
              <CustomSelect
                id="oci-share-account"
                value={accountId}
                options={accountOptions}
                onChange={handleAccountChange}
              />
            </div>
            <div className="grid gap-1">
              <label htmlFor="oci-share-region" className="text-xs text-muted">Region</label>
              <CustomSelect
                id="oci-share-region"
                value={region}
                options={regionOptions}
                placeholder={loadingRegions ? "載入中…" : "選擇 Region"}
                disabled={loadingRegions || regions.length === 0}
                onChange={handleRegionChange}
              />
            </div>
          </div>
          {loadingInstances ? (
            <p className="flex items-center gap-1 text-xs text-muted">
              <Loader2 aria-hidden size={12} className="animate-spin" />
              載入 OCI 執行個體中…
            </p>
          ) : instances.length === 0 ? (
            <p className="text-xs text-muted">此 Region 沒有 OCI 執行個體（可到 OCI 頁重新整理快取）。</p>
          ) : (
            <div className="max-h-40 overflow-y-auto rounded-md border p-2">
              {instances.map(instance => {
                const key = `${accountId}|${region}|${instance.id}`;
                return (
                  <label
                    key={instance.id}
                    className="flex cursor-pointer items-center gap-3 rounded-md px-2 py-1.5 text-sm transition-colors hover:bg-accent/10"
                  >
                    <Checkbox
                      checked={selectedKeys.has(key)}
                      onCheckedChange={() => toggleInstance(instance)}
                    />
                    <div className="flex min-w-0 flex-1 flex-col">
                      <span className="truncate font-mono text-xs" title={instance.id}>
                        {instance.displayName || instance.id}
                      </span>
                      <span className="truncate text-[11px] text-muted">
                        {instance.lifecycleState} · {instance.id}
                      </span>
                    </div>
                  </label>
                );
              })}
            </div>
          )}
        </>
      )}
      {selected.length > 0 ? (
        <div className="grid gap-1">
          <span className="text-xs text-muted">已選 OCI 執行個體（{selected.length}）</span>
          <div className="flex flex-wrap gap-2">
            {selected.map(target => {
              const key = targetKey(target);
              return (
                <span
                  key={key}
                  className="inline-flex max-w-full items-center gap-1 rounded-full border border-divider px-2 py-1 text-xs"
                >
                  <span className="truncate" title={`${target.instanceId} · ${ociRegionLabel(target.region)}`}>
                    {target.displayName || target.instanceId} · {ociRegionLabel(target.region)}
                  </span>
                  <button
                    type="button"
                    aria-label="移除 OCI 執行個體"
                    className="shrink-0 text-muted hover:text-foreground"
                    onClick={() => onChange(selected.filter(item => targetKey(item) !== key))}
                  >
                    <X aria-hidden size={12} />
                  </button>
                </span>
              );
            })}
          </div>
        </div>
      ) : null}
    </div>
  );
}
