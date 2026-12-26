'use client'

// 建立執行個體（Phase 2）：單頁表單——名稱／AD／shape（Flex 需 ocpu／記憶體）／
// 映像（依 shape 相容清單，前端依 OS 分組）／開機磁碟／VCN 子網／SSH 公鑰。
// 送出後為 PROVISIONING 過渡態，總覽頁會自動輪詢到 RUNNING。
import { useCallback, useEffect, useMemo, useState } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import { ArrowLeft, Loader2, Network, Plus, Trash2 } from "lucide-react";
import Link from "next/link";
import { toast } from "@heroui/react/toast";
import { Button } from "@heroui/react/button";
import { Card } from "@heroui/react/card";
import { Chip } from "@/components/chip";
import { apiFetch, readError, readJson, toastDanger } from "@/lib/api-client";
import { idTail, withDuplicateSuffix } from "@/lib/label-dedupe";
import { readDeploymentStream } from "@/lib/deployment-stream";
import { sshKeyTypeLabel, type SshPublicKeyOption } from "@/lib/ssh-keys";
import { CustomSelect } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Label } from "@/components/ui/label";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { ociRegionLabel } from "@/lib/oci-regions";

interface OciAccountOption {
  id: number
  name: string
  region: string
}

interface CreateOptions {
  availabilityDomains: Array<{ name: string }>
  shapes: Array<{ shape: string, isFlex: boolean, defaultOcpus: number, defaultMemoryInGBs: number }>
  networks: Array<{
    vcnId: string
    vcnName: string
    cidrBlock: string
    subnets: Array<{
      id: string
      displayName: string
      cidrBlock: string
      prohibitPublicIpOnLaunch: boolean
    }>
  }>
  compartments: Array<{ id: string, name: string, isRoot: boolean }>
  compartmentOcid: string
  region: string
}

interface OciImage {
  id: string
  displayName: string
  os: string
  osVersion: string
  sizeInGBs: number
  timeCreated: string | null
}

// Always Free 形狀的提示徽章
const FREE_SHAPES = new Set(["VM.Standard.A1.Flex", "VM.Standard.E2.1.Micro"]);

/** Shape 下拉標籤：免費型號標「免費」，其餘顯示 OCPU／記憶體規格。 */
function shapeOptionLabel(item: { shape: string, isFlex: boolean, defaultOcpus: number, defaultMemoryInGBs: number }): string {
  if (item.shape === "VM.Standard.A1.Flex") return `★ 免費 ARM · ${item.shape}（最多 4 OCPU / 24GB）`;
  if (item.shape === "VM.Standard.E2.1.Micro") return `★ 免費 AMD · ${item.shape}（1/8 OCPU / 1GB）`;
  // Flex 型號的數值是允許上限，固定型號為實際規格
  const cpu = item.isFlex ? `最多 ${item.defaultOcpus} OCPU` : `${item.defaultOcpus} OCPU`;
  const memory = item.isFlex ? `最多 ${item.defaultMemoryInGBs} GB` : `${item.defaultMemoryInGBs} GB`;
  return `${item.shape}（${cpu} / ${memory}）`;
}
const FREE_TIER_HINTS: Record<string, string> = {
  "VM.Standard.A1.Flex": "Always Free：帳號內合計最多 4 OCPU / 24 GB 記憶體",
  "VM.Standard.E2.1.Micro": "Always Free：每月 2 台（x86 微型）",
};

const DEFAULT_BOOT_VOLUME_GB = 50;
const MAX_BOOT_VOLUME_GB = 200;

export default function NewInstancePage() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const [accounts, setAccounts] = useState<OciAccountOption[]>([]);
  const [accountId, setAccountId] = useState("");
  const [options, setOptions] = useState<CreateOptions | null>(null);
  const [optionsLoading, setOptionsLoading] = useState(false);
  const [images, setImages] = useState<OciImage[]>([]);
  const [imagesLoading, setImagesLoading] = useState(false);

  const [displayName, setDisplayName] = useState("");
  // 目標 compartment（預設帳號 compartment，可選子區間）
  const [compartmentId, setCompartmentId] = useState("");
  const [ad, setAd] = useState("");
  const [shape, setShape] = useState("");
  const [ocpus, setOcpus] = useState(1);
  const [memoryInGBs, setMemoryInGBs] = useState(6);
  const [imageOs, setImageOs] = useState("");
  const [imageVersion, setImageVersion] = useState("");
  const [imageId, setImageId] = useState("");
  const [bootVolumeGB, setBootVolumeGB] = useState(DEFAULT_BOOT_VOLUME_GB);
  const [vcnId, setVcnId] = useState("");
  const [subnetId, setSubnetId] = useState("");
  const [assignPublicIp, setAssignPublicIp] = useState(true);
  // 開機即啟用 IPv6：建立後對 primary VNIC 執行完整開通（冪等）
  const [enableIpv6, setEnableIpv6] = useState(false);
  const [sshPublicKey, setSshPublicKey] = useState("");
  const [submitting, setSubmitting] = useState(false);
  // 公鑰庫（與 AWS 部署頁共用 /api/ssh-keys）
  const [sshKeys, setSshKeys] = useState<SshPublicKeyOption[]>([]);
  const [sshKeyMode, setSshKeyMode] = useState<"library" | "manual">("library");
  const [selectedSshKeyId, setSelectedSshKeyId] = useState<number | null>(null);
  const [loadingKeys, setLoadingKeys] = useState(false);
  // 建機進度日誌（與 AWS 部署頁同樣式）
  const [progressLog, setProgressLog] = useState<Array<{ time: string, message: string, details?: Record<string, unknown> }>>([]);
  // 多區域：訂閱區域清單與目前選定的目標區域
  const [subscribedRegions, setSubscribedRegions] = useState<string[]>([]);
  const [region, setRegion] = useState("");
  // 一鍵初始化網路（VCN／IGW／路由／安全清單／公開子網）
  const [initializingNetwork, setInitializingNetwork] = useState(false);
  const [networkStage, setNetworkStage] = useState("");

  // 載入公鑰庫並預設選第一把（與 AWS 部署頁一致的行為）
  const loadSshKeys = useCallback(async () => {
    setLoadingKeys(true);
    try {
      const response = await apiFetch("/api/ssh-keys");
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ keys: SshPublicKeyOption[] }>(response);
      const keys = payload.keys || [];
      setSshKeys(keys);
      if (keys.length > 0) {
        setSshKeyMode("library");
        setSelectedSshKeyId(previous => {
          const stillExists = keys.some(key => key.id === previous);
          const next = stillExists ? previous : keys[0].id;
          setSshPublicKey(keys.find(key => key.id === next)?.publicKey || "");
          return next;
        });
      } else {
        // 公鑰庫為空時改用貼上模式，避免使用者找不到輸入框
        setSshKeyMode("manual");
        setSelectedSshKeyId(null);
      }
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "載入公鑰庫失敗");
      setSshKeyMode("manual");
    } finally {
      setLoadingKeys(false);
    }
  }, []);

  const loadAccounts = useCallback(async () => {
    try {
      const response = await apiFetch("/api/oci-accounts");
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ accounts: OciAccountOption[] }>(response);
      setAccounts(payload.accounts);
      return payload.accounts;
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "載入 OCI 帳號失敗");
      return [];
    }
  }, []);

  const loadOptions = useCallback(async (targetAccountId: string, targetRegion: string = "") => {
    setOptionsLoading(true);
    setImages([]);
    try {
      const params = new URLSearchParams();
      if (targetAccountId) params.set("account_id", targetAccountId);
      if (targetRegion) params.set("region", targetRegion);
      const response = await apiFetch(`/api/instances/create-options?${params.toString()}`);
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<CreateOptions>(response);
      setOptions(payload);
      setCompartmentId(payload.compartmentOcid || "");

      // 預設值：第一個 AD；shape 優先 A1.Flex，其次 E2.1.Micro，最後第一個
      const firstAd = payload.availabilityDomains[0]?.name || "";
      setAd(firstAd);
      const preferredShape
        = payload.shapes.find(item => item.shape === "VM.Standard.A1.Flex")
          ?? payload.shapes.find(item => FREE_SHAPES.has(item.shape))
          ?? payload.shapes[0];
      if (preferredShape) {
        setShape(preferredShape.shape);
        setOcpus(preferredShape.isFlex ? Math.min(preferredShape.defaultOcpus || 1, 4) : 1);
        setMemoryInGBs(preferredShape.isFlex ? Math.min(Math.max(preferredShape.defaultMemoryInGBs || 6, 1), 24) : preferredShape.defaultMemoryInGBs || 1);
      }
      // 預設網路：第一個有子網的 VCN → 第一個（可配公網 IP 的）子網
      const firstNetwork = payload.networks.find(network => network.subnets.length > 0);
      if (firstNetwork) {
        setVcnId(firstNetwork.vcnId);
        const preferredSubnet = firstNetwork.subnets.find((subnet: { prohibitPublicIpOnLaunch: boolean }) => !subnet.prohibitPublicIpOnLaunch) ?? firstNetwork.subnets[0];
        setSubnetId(preferredSubnet.id);
        setAssignPublicIp(!preferredSubnet.prohibitPublicIpOnLaunch);
      } else {
        setVcnId("");
        setSubnetId("");
      }
      return preferredShape?.shape || "";
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "載入建機選項失敗");
      return "";
    } finally {
      setOptionsLoading(false);
    }
  }, []);

  const loadImages = useCallback(async (targetAccountId: string, targetShape: string, targetRegion: string = "") => {
    if (!targetShape) return;
    setImagesLoading(true);
    try {
      const params = new URLSearchParams({ shape: targetShape });
      if (targetAccountId) params.set("account_id", targetAccountId);
      if (targetRegion) params.set("region", targetRegion);
      const response = await apiFetch(`/api/instances/create-options/images?${params.toString()}`);
      if (!response.ok) throw new Error(await readError(response));
      const payload = await readJson<{ images: OciImage[] }>(response);
      setImages(payload.images);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "載入映像清單失敗");
    } finally {
      setImagesLoading(false);
    }
  }, []);

  // 訂閱區域清單（單次呼叫；快取空時後端自動回填，失敗時回退帳號預設區域）
  const loadSubscribedRegions = useCallback(async (targetAccountId: string, fallbackRegion = "") => {
    try {
      const response = await apiFetch(`/api/oci-accounts/${targetAccountId}/regions`);
      if (response.ok) {
        const payload = await readJson<{ regions?: Array<{ region: string, isHomeRegion: boolean, status?: string }> }>(response);
        const raw = payload.regions || [];
        const ready = raw.filter(item => item.status === "READY");
        const list = ready.length > 0 ? ready : raw;
        if (list.length > 0) {
          setSubscribedRegions(list.map(item => item.region));
          return list;
        }
      }
    } catch {
      // 回退帳號預設區域
    }
    if (fallbackRegion) {
      const fallback = [{ region: fallbackRegion, isHomeRegion: true }];
      setSubscribedRegions([fallbackRegion]);
      return fallback;
    }
    setSubscribedRegions([]);
    return [];
  }, []);

  useEffect(() => {
    let cancelled = false;
    async function init() {
      void loadSshKeys();
      const loaded = await loadAccounts();
      if (cancelled) return;
      // 由總覽頁帶入目前帳號／區域，避免建機頁跳回第一個帳號
      const requestedAccountId = searchParams.get("account_id") || "";
      const requestedRegion = searchParams.get("region") || "";
      const firstAccount = loaded.find(item => String(item.id) === requestedAccountId) ?? loaded[0];
      if (typeof firstAccount?.id === "number") {
        setAccountId(String(firstAccount.id));
        const regions = await loadSubscribedRegions(String(firstAccount.id), firstAccount.region || "");
        if (cancelled) return;
        const homeRegion = regions.find(item => item.region === requestedRegion)?.region
          || regions.find(item => item.isHomeRegion)?.region
          || regions[0]?.region
          || firstAccount.region
          || "";
        setRegion(homeRegion);
        await loadOptions(String(firstAccount.id), homeRegion);
      } else {
        setOptionsLoading(false);
      }
    }
    void init();
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // 帳號、shape 或區域變更 → 重載映像並重設選擇
  useEffect(() => {
    if (!shape || !accountId) return;
    let cancelled = false;
    async function reload() {
      await loadImages(accountId, shape, region);
      if (cancelled) return;
      setImageOs("");
      setImageVersion("");
      setImageId("");
    }
    void reload();
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [accountId, shape, region]);

  // 映像 OS 分組（不對 OS 名稱寫死）
  const osList = useMemo(() => {
    const seen = new Map<string, number>();
    for (const image of images) {
      if (image.os) seen.set(image.os, (seen.get(image.os) || 0) + 1);
    }
    return [...seen.entries()].sort((a, b) => b[1] - a[1]).map(([os]) => os);
  }, [images]);

  // 未（或尚不可）選擇時以 render 派生預設值，避免 effect 內同步 setState
  const effectiveOs = imageOs && osList.includes(imageOs)
    ? imageOs
    : (osList.find(os => os.includes("Ubuntu")) || osList[0] || "");
  const versionList = useMemo(() => {
    const seen = new Set<string>();
    for (const image of images) {
      if (image.os === effectiveOs && image.osVersion) seen.add(image.osVersion);
    }
    return [...seen];
  }, [images, effectiveOs]);
  const effectiveVersion = imageVersion && versionList.includes(imageVersion)
    ? imageVersion
    : (versionList[0] || "");
  const variantList = useMemo(
    () => images.filter(image => image.os === effectiveOs && image.osVersion === effectiveVersion),
    [images, effectiveOs, effectiveVersion],
  );
  const effectiveImageId = imageId && variantList.some(image => image.id === imageId)
    ? imageId
    : (variantList[0]?.id || "");

  const selectedImage = images.find(image => image.id === effectiveImageId) || null;
  const selectedShape = options?.shapes.find(item => item.shape === shape) || null;
  const selectedVcn = options?.networks.find(network => network.vcnId === vcnId) || null;
  const selectedSubnet = selectedVcn?.subnets.find(subnet => subnet.id === subnetId) || null;
  // 私有子網無法配公網 IP
  const canAssignPublicIp = Boolean(selectedSubnet && !selectedSubnet.prohibitPublicIpOnLaunch);
  const hasAnyVcn = (options?.networks?.length ?? 0) > 0;
  const hasAnyPublicSubnet = Boolean(
    options?.networks?.some(network =>
      network.subnets.some(subnet => !subnet.prohibitPublicIpOnLaunch),
    ),
  );
  // 選項載入完成後，若本區無任何 VCN 或既有 VCN 皆無可用公開子網，顯示初始化按鈕
  const showNetworkInit = initializingNetwork || (Boolean(options) && !optionsLoading && !hasAnyPublicSubnet);
  const minBootGB = Math.max(DEFAULT_BOOT_VOLUME_GB, selectedImage?.sizeInGBs ? selectedImage.sizeInGBs + 1 : DEFAULT_BOOT_VOLUME_GB);

  function onVcnChange(nextVcnId: string) {
    setVcnId(nextVcnId);
    const network = options?.networks.find(item => item.vcnId === nextVcnId);
    const preferredSubnet = network?.subnets.find(subnet => !subnet.prohibitPublicIpOnLaunch) ?? network?.subnets[0];
    setSubnetId(preferredSubnet?.id || "");
    setAssignPublicIp(preferredSubnet ? !preferredSubnet.prohibitPublicIpOnLaunch : true);
  }

  function onSubnetChange(nextSubnetId: string) {
    setSubnetId(nextSubnetId);
    const subnet = selectedVcn?.subnets.find(item => item.id === nextSubnetId);
    setAssignPublicIp(subnet ? !subnet.prohibitPublicIpOnLaunch : true);
  }

  const sshKeyValid = /^\s*ssh-(ed25519|rsa|dss|ecdsa)\b/.test(sshPublicKey) || /^\s*ecdsa-sha2-\b/.test(sshPublicKey);
  // 一鍵初始化網路：建立完成後重載建機選項（新的 VCN／子網會自動帶入）
  async function initializeNetworkNow() {
    if (!accountId) return;
    setInitializingNetwork(true);
    setNetworkStage("");
    try {
      const response = await apiFetch("/api/instances/network/init", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ accountId, region }),
      });
      const result = await readDeploymentStream(response, {
        onProgress: (label: string, details?: Record<string, unknown>) =>
          setNetworkStage(typeof details?.message === "string" ? details.message : label),
        stageLabels: {
          vcn: "建立 VCN",
          igw: "建立 Internet Gateway",
          route: "建立路由表",
          "security-list": "建立安全清單",
          subnet: "建立公開子網",
          done: "完成",
        },
      });
      toast.success(String(result.message || "網路初始化完成"));
      await loadOptions(accountId, region);
    } catch (error) {
      toastDanger(error instanceof Error ? error.message : "初始化網路失敗");
    } finally {
      setInitializingNetwork(false);
      setNetworkStage("");
    }
  }

  const canSubmit = Boolean(
    accountId
    && region
    && displayName
    && ad
    && shape
    && effectiveImageId
    && subnetId
    && sshKeyValid
    && bootVolumeGB >= minBootGB
    && bootVolumeGB <= MAX_BOOT_VOLUME_GB
    && !submitting,
  );

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    if (!canSubmit) return;
    setSubmitting(true);
    setProgressLog([]);
    appendLog("開始建立執行個體", {
      account: accounts.find(item => String(item.id) === accountId)?.name || accountId,
      region,
      shape,
      image: selectedImage?.displayName || effectiveImageId,
      availabilityDomain: ad,
    });
    try {
      appendLog(`送出 LaunchInstance（${shape}）…`);
      const response = await apiFetch("/api/instances/create", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          accountId,
          region,
          displayName,
          ...(compartmentId ? { compartmentId } : {}),
          availabilityDomain: ad,
          shape,
          ...(selectedShape?.isFlex ? { ocpus, memoryInGBs } : {}),
          imageOcid: effectiveImageId,
          bootVolumeSizeInGBs: bootVolumeGB,
          subnetOcid: subnetId,
          assignPublicIp: canAssignPublicIp ? assignPublicIp : false,
          ipv6: enableIpv6,
          sshPublicKey,
        }),
      });
      if (!response.ok) {
        const message = await readError(response);
        appendLog("建立失敗", { error: message });
        throw new Error(message);
      }
      const payload = await readJson<{
        message?: string,
        instanceId?: string,
        lifecycleState?: string,
        region?: string,
        ipv6Address?: string | null,
        ipv6Warning?: string,
      }>(response);
      appendLog(`執行個體已建立：${payload.instanceId || "（未回傳 OCID）"}`, {
        lifecycleState: payload.lifecycleState || null,
        region: payload.region || region,
        ...(payload.ipv6Address ? { ipv6Address: payload.ipv6Address } : {}),
      });
      if (payload.ipv6Warning) {
        appendLog("IPv6 開通警告", { warning: payload.ipv6Warning });
      }
      appendLog("完成，即將返回清單頁");
      toast.success(payload.message || "建立已送出");
      router.push("/oci/instances");
    } catch (error) {
      appendLog("流程中止", { error: error instanceof Error ? error.message : String(error) });
      toastDanger(error instanceof Error ? error.message : "建立執行個體失敗");
      setSubmitting(false);
    }
  }

  /** 追加一筆建機進度（與 AWS 部署頁同樣式）。 */
  function appendLog(message: string, details?: Record<string, unknown>) {
    setProgressLog(previous => [
      ...previous,
      { time: new Date().toLocaleTimeString("zh-TW"), message, ...(details ? { details } : {}) },
    ]);
  }



  return (
    <div className="flex w-full flex-col gap-6">
      <div className="flex items-center gap-3">
        <Link href="/oci/instances" aria-label="回執行個體總覽" className="text-muted hover:text-foreground">
          <ArrowLeft aria-hidden size={20} />
        </Link>
        <div>
          <h2 className="text-2xl font-bold tracking-tight">建立執行個體</h2>
          <p className="text-sm text-muted">
            {options ? `${ociRegionLabel(options.region)} · compartment 即時選項` : "載入 compartment 選項中"}
          </p>
        </div>
      </div>

      {accounts.length === 0 && !optionsLoading ? (
        <Card>
          <Card.Content className="grid gap-2 p-8 text-center">
            <p className="text-sm text-muted">尚未設定 OCI 帳號。</p>
            <div><Link href="/accounts" className="text-sm underline underline-offset-4">前往帳號管理新增</Link></div>
          </Card.Content>
        </Card>
      ) : (
        <>
        <form className="grid gap-4" onSubmit={submit}>
          {/* 基本設定 */}
          <Card>
            <Card.Content className="grid gap-4 p-6">
              <h3 className="text-base font-semibold">基本設定</h3>
              <div className="grid gap-4 sm:grid-cols-2">
                <div className="grid gap-2">
                  <label htmlFor="new-account" className="text-sm font-medium">OCI 帳號</label>
                  <CustomSelect
                    id="new-account"
                    value={accountId}
                    placeholder="請選擇 OCI 帳號"
                    disabled={optionsLoading || submitting}
                    options={accounts.map(account => ({
                      value: String(account.id),
                      label: account.name,
                    }))}
                    onChange={async val => {
                      setAccountId(val);
                      const fallbackRegion = accounts.find(item => String(item.id) === val)?.region || "";
                      const regions = await loadSubscribedRegions(val, fallbackRegion);
                      const homeRegion = regions.find(item => item.isHomeRegion)?.region || regions[0]?.region || fallbackRegion;
                      setRegion(homeRegion);
                      await loadOptions(val, homeRegion);
                    }}
                  />
                </div>
                <div className="grid gap-2">
                  <label htmlFor="new-region" className="text-sm font-medium">目標區域</label>
                  <CustomSelect
                    id="new-region"
                    value={region}
                    placeholder="請選擇區域"
                    disabled={submitting || optionsLoading || subscribedRegions.length === 0}
                    options={subscribedRegions.map(item => ({
                      value: item,
                      label: ociRegionLabel(item),
                    }))}
                    onChange={async val => {
                      setRegion(val);
                      // 區域切換：AD／shape／VCN／子網全部依新區域重載
                      await loadOptions(accountId, val);
                    }}
                  />
                  <p className="text-xs text-muted">
                    來自帳號的已訂閱區域；Always Free 額度僅適用主（home）region。
                  </p>
                </div>
                <div className="grid gap-2">
                  <Label htmlFor="new-name" className="text-sm font-medium">名稱</Label>
                  <Input
                    id="new-name"
                    placeholder="my-a1-instance"
                    value={displayName}
                    onChange={event => setDisplayName(event.target.value)}
                    disabled={submitting}
                  />
                </div>
                <div className="grid gap-2">
                  <label htmlFor="new-compartment" className="text-sm font-medium">Compartment（區間）</label>
                  <CustomSelect
                    id="new-compartment"
                    value={compartmentId}
                    placeholder="使用帳號預設 compartment"
                    disabled={submitting || optionsLoading || (options?.compartments?.length || 0) <= 1}
                    options={withDuplicateSuffix(
                      (options?.compartments || []).map(item => ({
                        value: item.id,
                        label: `${item.name}${item.isRoot ? "（根）" : ""}`,
                      })),
                      option => idTail(option.value),
                    )}
                    onChange={setCompartmentId}
                  />
                  <p className="text-xs text-muted">建立到哪個區間；預設為帳號設定的 compartment。</p>
                </div>
                <div className="grid gap-2">
                  <label htmlFor="new-ad" className="text-sm font-medium">Availability Domain</label>
                  <CustomSelect
                    id="new-ad"
                    value={ad}
                    placeholder="請選擇 Availability Domain"
                    disabled={submitting || optionsLoading}
                    options={(options?.availabilityDomains || []).map(domain => ({
                      value: domain.name,
                      label: domain.name,
                    }))}
                    onChange={setAd}
                  />
                </div>
              </div>
            </Card.Content>
          </Card>

          {/* Shape 與映像 */}
          <Card>
            <Card.Content className="grid gap-4 p-6">
              <h3 className="text-base font-semibold">Shape 與映像</h3>
              <div className="grid gap-4 sm:grid-cols-2">
                <div className="grid gap-2">
                  <label htmlFor="new-shape" className="text-sm font-medium">Shape</label>
                  <CustomSelect
                    id="new-shape"
                    value={shape}
                    placeholder="請選擇 Shape"
                    disabled={submitting || optionsLoading}
                    options={(options?.shapes || []).map(item => ({
                      value: item.shape,
                      label: shapeOptionLabel(item),
                    }))}
                    onChange={setShape}
                  />
                  {FREE_TIER_HINTS[shape] ? (
                    <p className="text-xs text-muted">
                      <Chip variant="secondary" size="sm">Always Free</Chip>{" "}{FREE_TIER_HINTS[shape]}
                    </p>
                  ) : null}
                </div>
                <div className="grid gap-2" />
                {selectedShape?.isFlex ? (
                  <>
                    <div className="grid gap-2">
                      <Label htmlFor="new-ocpus" className="text-sm font-medium">OCPU</Label>
                      <Input
                        id="new-ocpus"
                        type="number"
                        min={1}
                        max={shape === "VM.Standard.A1.Flex" ? 4 : 64}
                        value={ocpus}
                        onChange={event => setOcpus(Number(event.target.value))}
                        disabled={submitting}
                      />
                    </div>
                    <div className="grid gap-2">
                      <Label htmlFor="new-memory" className="text-sm font-medium">記憶體（GB）</Label>
                      <Input
                        id="new-memory"
                        type="number"
                        min={1}
                        max={shape === "VM.Standard.A1.Flex" ? 24 : 1024}
                        value={memoryInGBs}
                        onChange={event => setMemoryInGBs(Number(event.target.value))}
                        disabled={submitting}
                      />
                    </div>
                  </>
                ) : null}
                <div className="grid gap-2 sm:col-span-2">
                  <label htmlFor="new-image-os" className="text-sm font-medium">作業系統</label>
                  <CustomSelect
                    id="new-image-os"
                    value={imageOs}
                    placeholder="請選擇作業系統"
                    disabled={submitting || imagesLoading || osList.length === 0}
                    options={osList.map(os => ({ value: os, label: os }))}
                    onChange={val => {
                      setImageOs(val);
                      setImageVersion("");
                      setImageId("");
                    }}
                  />
                </div>
                <div className="grid gap-2 sm:col-span-2">
                  <label htmlFor="new-image-version" className="text-sm font-medium">版本</label>
                  <CustomSelect
                    id="new-image-version"
                    value={effectiveVersion}
                    placeholder="請選擇版本"
                    disabled={submitting || imagesLoading || versionList.length === 0}
                    options={versionList.map(version => ({ value: version, label: version }))}
                    onChange={val => {
                      setImageVersion(val);
                      setImageId("");
                    }}
                  />
                </div>
                <div className="grid gap-2 sm:col-span-2">
                  <label htmlFor="new-image" className="text-sm font-medium">映像</label>
                  <CustomSelect
                    id="new-image"
                    value={effectiveImageId}
                    placeholder={imagesLoading ? "載入映像清單中..." : "請選擇映像"}
                    disabled={submitting || imagesLoading || variantList.length === 0}
                    options={withDuplicateSuffix(
                      variantList.map(image => ({
                        value: image.id,
                        label: image.displayName,
                      })),
                      option => idTail(option.value),
                    )}
                    onChange={setImageId}
                  />
                  {imagesLoading ? (
                    <p className="flex items-center gap-2 text-xs text-muted">
                      <Loader2 aria-hidden size={12} className="animate-spin" />載入映像清單…
                    </p>
                  ) : selectedImage ? (
                    <p className="text-xs text-muted">
                      映像需求約 {selectedImage.sizeInGBs || "?"} GB；發布時間
                      {selectedImage.timeCreated ? ` ${new Date(selectedImage.timeCreated).toLocaleDateString("zh-TW")}` : "—"}
                    </p>
                  ) : null}
                </div>
                <div className="grid gap-2">
                  <Label htmlFor="new-boot" className="text-sm font-medium">開機磁碟（GB）</Label>
                  <Input
                    id="new-boot"
                    type="number"
                    min={minBootGB}
                    max={MAX_BOOT_VOLUME_GB}
                    value={bootVolumeGB}
                    onChange={event => setBootVolumeGB(Number(event.target.value))}
                    disabled={submitting}
                  />
                  <p className="text-xs text-muted">{minBootGB}–{MAX_BOOT_VOLUME_GB} GB（Always Free 合計 200 GB）</p>
                </div>
              </div>
            </Card.Content>
          </Card>

          {/* 網路與存取 */}
          <Card>
            <Card.Content className="grid gap-4 p-6">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h3 className="text-base font-semibold">網路與存取</h3>
                {showNetworkInit ? (
                  <Button
                    size="sm"
                    variant="secondary"
                    isDisabled={initializingNetwork || optionsLoading || !accountId}
                    onPress={initializeNetworkNow}
                  >
                    {initializingNetwork
                      ? <Loader2 aria-hidden size={16} className="mr-2 animate-spin" />
                      : <Network aria-hidden size={16} className="mr-2" />}
                    {initializingNetwork ? (networkStage || "初始化中…") : "一鍵初始化網路"}
                  </Button>
                ) : null}
              </div>
              {showNetworkInit ? (
                <p className="text-xs text-muted">
                  {hasAnyVcn
                    ? "既有 VCN 尚無可配置公網 IP 的公開子網。若需公開連線，按「一鍵初始化網路」建立一組含公開子網的網路。"
                    : "此 compartment 尚無可用的 VCN／子網。按「一鍵初始化網路」自動建立 VCN、Internet Gateway、路由、安全清單（22／80／443）與公開子網。"}
                </p>
              ) : null}
              <div className="grid gap-4 sm:grid-cols-2">
                <div className="grid gap-2">
                  <label htmlFor="new-vcn" className="text-sm font-medium">VCN</label>
                  <CustomSelect
                    id="new-vcn"
                    value={vcnId}
                    placeholder="請選擇 VCN"
                    disabled={submitting || optionsLoading}
                    options={(options?.networks || []).map(network => ({
                      value: network.vcnId,
                      label: `${network.vcnName} (${network.cidrBlock})`,
                    }))}
                    onChange={onVcnChange}
                  />
                </div>
                <div className="grid gap-2">
                  <label htmlFor="new-subnet" className="text-sm font-medium">子網</label>
                  <CustomSelect
                    id="new-subnet"
                    value={subnetId}
                    placeholder={!vcnId ? "請先選擇 VCN" : "請選擇子網"}
                    disabled={submitting || optionsLoading || !vcnId}
                    options={(selectedVcn?.subnets || []).map(subnet => ({
                      value: subnet.id,
                      label: `${subnet.displayName} (${subnet.cidrBlock})`,
                    }))}
                    onChange={onSubnetChange}
                  />
                  {selectedSubnet?.prohibitPublicIpOnLaunch ? (
                    <p className="text-xs text-muted">此為私有子網，無法配置公網 IP。</p>
                  ) : null}
                </div>
                {canAssignPublicIp ? (
                  <div className="flex items-center justify-between rounded-lg border border-divider p-3 sm:col-span-2">
                    <div className="space-y-0.5 pr-3">
                      <Label htmlFor="assign-public-ip-switch" className="text-sm font-medium cursor-pointer">配置臨時公網 IP</Label>
                      <p className="text-xs text-muted">建立時自動向 OCI 申請臨時公網 IP 位址</p>
                    </div>
                    <Switch
                      id="assign-public-ip-switch"
                      checked={assignPublicIp}
                      onCheckedChange={setAssignPublicIp}
                      disabled={submitting}
                    />
                  </div>
                ) : null}
                <div className="flex items-center justify-between rounded-lg border border-divider p-3 sm:col-span-2">
                  <div className="space-y-0.5 pr-3">
                    <Label htmlFor="enable-ipv6-switch" className="text-sm font-medium cursor-pointer">啟用 IPv6</Label>
                    <p className="text-xs text-muted">建立後自動完成 IPv6 開通（子網 /64 → 路由 → 防火牆 → 指派位址）；開通後無法關閉</p>
                  </div>
                  <Switch
                    id="enable-ipv6-switch"
                    checked={enableIpv6}
                    onCheckedChange={setEnableIpv6}
                    disabled={submitting}
                  />
                </div>
                <div className="grid gap-3 sm:col-span-2">
                  <div className="grid gap-2">
                    <label htmlFor="new-ssh-key-id" className="text-sm font-medium">從公鑰庫選擇</label>
                    <CustomSelect
                      id="new-ssh-key-id"
                      value={sshKeyMode === "library" ? String(selectedSshKeyId ?? "") : ""}
                      placeholder={loadingKeys ? "載入中..." : "請選擇已儲存的公鑰"}
                      disabled={loadingKeys || submitting}
                      options={sshKeys.map(key => ({
                        value: String(key.id),
                        label: `${key.label}（${sshKeyTypeLabel(key.publicKey)}）`,
                      }))}
                      onChange={val => {
                        setSshKeyMode("library");
                        setSelectedSshKeyId(val ? Number(val) : null);
                        const picked = sshKeys.find(key => String(key.id) === val);
                        setSshPublicKey(picked?.publicKey || "");
                      }}
                    />
                    <div className="flex items-center gap-2 text-xs">
                      <button
                        type="button"
                        className={sshKeyMode === "manual" ? "underline underline-offset-4" : "text-muted hover:text-foreground"}
                        onClick={() => { setSshKeyMode("manual"); setSelectedSshKeyId(null); }}
                      >
                        或手動貼上公鑰
                      </button>
                      {!loadingKeys && sshKeys.length === 0 ? (
                        <span className="text-muted">（尚無公鑰，請先到設定頁新增）</span>
                      ) : null}
                    </div>
                  </div>
                  {sshKeyMode === "manual" ? (
                    <div className="grid gap-2">
                      <Label htmlFor="new-ssh" className="text-sm font-medium">SSH 公鑰</Label>
                      <Textarea
                        id="new-ssh"
                        className="min-h-24 font-mono text-xs"
                        spellCheck={false}
                        placeholder={"ssh-ed25519 AAAA… user@host"}
                        value={sshPublicKey}
                        onChange={event => setSshPublicKey(event.target.value)}
                        disabled={submitting}
                      />
                      <p className="text-xs text-muted">OpenSSH 格式（ssh-ed25519 / ssh-rsa 開頭）；會寫入主機的 authorized_keys。</p>
                    </div>
                  ) : sshPublicKey ? (
                    <p className="text-xs text-muted">
                      將使用：<span className="font-mono">{sshPublicKey.trim().split(/\s+/).slice(0, 2).join(" ").slice(0, 72)}…</span>
                    </p>
                  ) : null}
                </div>
              </div>
            </Card.Content>
          </Card>

          <div className="flex justify-end gap-2">
            <Link href="/oci/instances">
              <Button variant="secondary" isDisabled={submitting}>取消</Button>
            </Link>
            <Button type="submit" isDisabled={!canSubmit}>
              {submitting ? <Loader2 aria-hidden size={16} className="animate-spin" /> : <Plus aria-hidden size={16} />}
              建立執行個體
            </Button>
          </div>
        </form>

        {/* 建機進度日誌（與 AWS 部署頁同樣式） */}
        <Card>
          <Card.Content className="p-6">
            <div className="flex items-center justify-between">
              <div>
                <h3 className="text-base font-semibold">建立進度</h3>
                <p className="text-sm text-muted">送出後的每一步都會即時記錄於此</p>
              </div>
              <Button
                variant="ghost"
                aria-label="清空進度"
                isDisabled={progressLog.length === 0 || submitting}
                onPress={() => setProgressLog([])}
              >
                <Trash2 aria-hidden size={16} />
              </Button>
            </div>
            {progressLog.length === 0 ? (
              <div className="py-8 text-center text-sm text-muted">尚未執行建立流程</div>
            ) : (
              <div className="mt-4 h-72 overflow-y-auto rounded-md border">
                <div className="divide-y">
                  {progressLog.map((entry, index) => (
                    <div key={index} className="p-3 text-sm">
                      <div className="flex gap-2">
                        <span className="shrink-0 font-mono text-xs text-muted">{entry.time}</span>
                        <span>{entry.message}</span>
                      </div>
                      {entry.details ? (
                        <pre className="mt-2 overflow-x-auto whitespace-pre-wrap text-xs text-muted">
                          {JSON.stringify(entry.details, null, 2)}
                        </pre>
                      ) : null}
                    </div>
                  ))}
                </div>
              </div>
            )}
          </Card.Content>
        </Card>
        </>
      )}
    </div>
  );
}
