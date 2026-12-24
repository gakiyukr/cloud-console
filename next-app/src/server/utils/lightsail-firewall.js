// Lightsail 防火牆（一鍵全開與細部規則管理）。
// Lightsail 每個執行個體有獨立的 IPv4 與 IPv6 公網防火牆：只支援「允許」入站
// 規則、出站一律允許，且只作用於公網 IP 的入站流量（私人 IP 不受控管）。
// PutInstancePublicPorts 會以請求中的 portInfos 完整取代目前規則，因此
// 「全開」等於送出單一 protocol=all、埠 0–65535、來源 0.0.0.0/0 的規則；
// 已啟用 IPv6（dualstack）時同一條規則再帶 ipv6Cidrs ::/0。
// 單一規則的新增／刪除使用 OpenInstancePublicPorts／CloseInstancePublicPorts
// （只影響指定規則），編輯則先讀取全部規則再以 PutInstancePublicPorts 完整替換。
import { AwsRequestError, lightsailQuery } from "./aws-lightsail.js";

const ALL_PORTS_FROM = 0;
const ALL_PORTS_TO = 65535;
const ACCESS_PROTOCOL_ALL = "all";
const RULE_PROTOCOLS = new Set(["tcp", "udp", "icmp", "icmpv6", "all"]);
const MAX_RULE_CIDRS = 60;
const SUPPORTED_CIDR_ALIASES = new Set(["lightsail-connect"]);

// IPv4 位址或 CIDR（單一 IP 或 0–32 前綴）。
const IPV4_CIDR_RE = /^(?:(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)\.){3}(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(?:\/(?:3[0-2]|[12]?\d))?$/;
// IPv6 位址或 CIDR（需含冒號，允許 :: 壓縮與 0–128 前綴）。
const IPV6_CIDR_RE = /^(?:[0-9a-fA-F]{0,4}:){2,7}[0-9a-fA-F]{0,4}(?:\/(?:12[0-8]|1[01]\d|[1-9]?\d))?$/;

/** 判斷執行個體是否已啟用 IPv6：dualstack 或已有 IPv6 位址。 */
function isIpv6Enabled(instance) {
  const addresses = Array.isArray(instance?.ipv6Addresses) ? instance.ipv6Addresses : [];
  return String(instance?.ipAddressType || "").toLowerCase() === "dualstack" || addresses.length > 0;
}

/**
 * 建構全開防火牆的 PortInfo 陣列。
 * @param {boolean} ipv6Enabled 是否同時開放 IPv6 來源 ::/0
 * @returns {Array<{ fromPort: number, toPort: number, protocol: string, cidrs: string[], ipv6Cidrs?: string[] }>}
 */
export function buildOpenAllPortInfos(ipv6Enabled) {
  const rule = {
    fromPort: ALL_PORTS_FROM,
    toPort: ALL_PORTS_TO,
    protocol: ACCESS_PROTOCOL_ALL,
    cidrs: ["0.0.0.0/0"],
  };
  if (ipv6Enabled) {
    rule.ipv6Cidrs = ["::/0"];
  }
  return [rule];
}

/**
 * 一鍵開全部 Lightsail 防火牆。
 * 先讀取執行個體判斷 IPv6 是否啟用，再以單一 all 規則取代現有規則。
 * @param {object} env 已注入 AWS 憑證的環境
 * @param {{ region: string, instanceId: string }} machine D1 機器記錄
 * @returns {Promise<{ ipv6Opened: boolean, portInfo: Record<string, unknown> }>}
 */
export async function openLightsailFirewall(env, machine) {
  const { region, instanceId: instanceName } = machine;
  const response = await lightsailQuery(region, env, "GetInstance", { instanceName });
  const instance = response?.instance;
  if (!instance) {
    throw new AwsRequestError("找不到 Lightsail 執行個體", 404);
  }
  const ipv6Enabled = isIpv6Enabled(instance);
  const portInfos = buildOpenAllPortInfos(ipv6Enabled);
  await lightsailQuery(region, env, "PutInstancePublicPorts", { instanceName, portInfos });
  return { ipv6Opened: ipv6Enabled, portInfo: portInfos[0] };
}

/** 正規化字串清單（去空白、去重、驗證數量）。 */
function normalizeStringList(value, label) {
  if (value === undefined || value === null) return [];
  if (!Array.isArray(value)) {
    throw new AwsRequestError(`${label} 必須是陣列`, 400);
  }
  const list = [];
  for (const raw of value) {
    if (typeof raw !== "string") {
      throw new AwsRequestError(`${label} 必須是字串陣列`, 400);
    }
    const item = raw.trim();
    if (!item) continue;
    if (!list.includes(item)) list.push(item);
  }
  if (list.length > MAX_RULE_CIDRS) {
    throw new AwsRequestError(`${label} 最多 ${MAX_RULE_CIDRS} 筆`, 400);
  }
  return list;
}

function parsePortNumber(value, label) {
  const port = Number(value);
  if (!Number.isInteger(port) || port < -1 || port > 65535) {
    throw new AwsRequestError(`${label} 必須是 -1 到 65535 的整數`, 400);
  }
  return port;
}

/**
 * 驗證並正規化使用者提交的 Lightsail 防火牆規則。
 * @param {unknown} input
 * @returns {{ fromPort: number, toPort: number, protocol: string, cidrs: string[], ipv6Cidrs: string[], cidrListAliases?: string[] }}
 */
export function normalizeLightsailRuleInput(input) {
  if (!input || typeof input !== "object") {
    throw new AwsRequestError("規則格式無效", 400);
  }
  const source = /** @type {Record<string, unknown>} */ (input);
  const protocol = String(source.protocol || "").trim().toLowerCase();
  if (!RULE_PROTOCOLS.has(protocol)) {
    throw new AwsRequestError("protocol 必須為 tcp、udp、icmp、icmpv6 或 all", 400);
  }

  const cidrs = normalizeStringList(source.cidrs, "IPv4 CIDR");
  for (const cidr of cidrs) {
    if (!IPV4_CIDR_RE.test(cidr)) {
      throw new AwsRequestError(`IPv4 CIDR 格式無效：${cidr}`, 400);
    }
  }
  const ipv6Cidrs = normalizeStringList(source.ipv6Cidrs, "IPv6 CIDR");
  for (const cidr of ipv6Cidrs) {
    if (!IPV6_CIDR_RE.test(cidr)) {
      throw new AwsRequestError(`IPv6 CIDR 格式無效：${cidr}`, 400);
    }
  }
  const aliases = normalizeStringList(source.cidrListAliases, "CIDR 別名");
  for (const alias of aliases) {
    if (!SUPPORTED_CIDR_ALIASES.has(alias)) {
      throw new AwsRequestError(`不支援的 CIDR 別名：${alias}`, 400);
    }
  }
  if (cidrs.length + ipv6Cidrs.length + aliases.length === 0) {
    throw new AwsRequestError("至少需要一個來源 CIDR（IPv4 或 IPv6）", 400);
  }

  const hasFrom = source.fromPort !== undefined && source.fromPort !== null && source.fromPort !== "";
  const hasTo = source.toPort !== undefined && source.toPort !== null && source.toPort !== "";
  let fromPort;
  let toPort;
  if (protocol === "all") {
    fromPort = hasFrom ? parsePortNumber(source.fromPort, "fromPort") : ALL_PORTS_FROM;
    toPort = hasTo ? parsePortNumber(source.toPort, "toPort") : ALL_PORTS_TO;
    if (fromPort < 0 || toPort < 0 || fromPort > toPort) {
      throw new AwsRequestError("all 的埠範圍須在 0–65535 且起始不得大於結束", 400);
    }
  } else if (protocol === "tcp" || protocol === "udp") {
    if (!hasFrom || !hasTo) {
      throw new AwsRequestError("TCP／UDP 規則必須指定 fromPort 與 toPort", 400);
    }
    fromPort = parsePortNumber(source.fromPort, "fromPort");
    toPort = parsePortNumber(source.toPort, "toPort");
    if (fromPort < 0 || toPort > 65535 || fromPort > toPort) {
      throw new AwsRequestError("TCP／UDP 埠範圍須在 0–65535 且起始不得大於結束", 400);
    }
  } else {
    // ICMP／ICMPv6：fromPort 為 type、toPort 為 code；-1 代表全部。
    fromPort = hasFrom ? parsePortNumber(source.fromPort, "fromPort") : -1;
    toPort = hasTo ? parsePortNumber(source.toPort, "toPort") : -1;
  }

  const rule = { fromPort, toPort, protocol, cidrs, ipv6Cidrs };
  if (aliases.length > 0) {
    rule.cidrListAliases = aliases;
  }
  return rule;
}

/** 將規則轉為 Lightsail PortInfo（只帶有內容的欄位）。 */
function toPortInfo(rule) {
  const portInfo = {
    fromPort: rule.fromPort,
    toPort: rule.toPort,
    protocol: rule.protocol,
  };
  if (Array.isArray(rule.cidrs) && rule.cidrs.length > 0) portInfo.cidrs = rule.cidrs;
  if (Array.isArray(rule.ipv6Cidrs) && rule.ipv6Cidrs.length > 0) portInfo.ipv6Cidrs = rule.ipv6Cidrs;
  if (Array.isArray(rule.cidrListAliases) && rule.cidrListAliases.length > 0) {
    portInfo.cidrListAliases = rule.cidrListAliases;
  }
  return portInfo;
}

/**
 * 規則的穩定鍵：用於 UI 定位與 PATCH／DELETE 的樂觀鎖。
 * 欄位順序與來源清單排序固定，GET 與後續操作可重算相同鍵。
 */
export function lightsailRuleKey(rule) {
  const sorted = (list) => [...(Array.isArray(list) ? list : [])].map(String).sort();
  return JSON.stringify({
    protocol: String(rule?.protocol || "").toLowerCase(),
    fromPort: Number(rule?.fromPort ?? -1),
    toPort: Number(rule?.toPort ?? -1),
    cidrs: sorted(rule?.cidrs),
    ipv6Cidrs: sorted(rule?.ipv6Cidrs),
    cidrListAliases: sorted(rule?.cidrListAliases),
  });
}

/** 讀取並正規化執行個體目前開啟的防火牆規則（GetInstancePortStates）。 */
export async function listLightsailFirewallRules(env, machine) {
  const response = await lightsailQuery(machine.region, env, "GetInstancePortStates", {
    instanceName: machine.instanceId,
  });
  const states = Array.isArray(response?.portStates) ? response.portStates : [];
  const rules = [];
  for (const state of states) {
    if (state?.state && String(state.state).toLowerCase() !== "open") continue;
    const protocol = String(state?.protocol || "").toLowerCase();
    if (!RULE_PROTOCOLS.has(protocol)) continue;
    const rule = {
      fromPort: Number.isInteger(state?.fromPort)
        ? state.fromPort
        : (protocol === "all" ? ALL_PORTS_FROM : -1),
      toPort: Number.isInteger(state?.toPort)
        ? state.toPort
        : (protocol === "all" ? ALL_PORTS_TO : -1),
      protocol,
      cidrs: Array.isArray(state?.cidrs) ? state.cidrs.map(String) : [],
      ipv6Cidrs: Array.isArray(state?.ipv6Cidrs) ? state.ipv6Cidrs.map(String) : [],
      cidrListAliases: Array.isArray(state?.cidrListAliases) ? state.cidrListAliases.map(String) : [],
    };
    rules.push({ key: lightsailRuleKey(rule), ...rule, state: String(state?.state || "open") });
  }
  return rules;
}

/** 新增一條規則（OpenInstancePublicPorts，保留現有其他規則）。 */
export async function addLightsailFirewallRule(env, machine, input) {
  const rule = normalizeLightsailRuleInput(input);
  await lightsailQuery(machine.region, env, "OpenInstancePublicPorts", {
    instanceName: machine.instanceId,
    portInfo: toPortInfo(rule),
  });
  return { key: lightsailRuleKey(rule), rule };
}

/** 刪除一條規則（先讀取目前規則找到完整 PortInfo，再 CloseInstancePublicPorts）。 */
export async function deleteLightsailFirewallRule(env, machine, key) {
  const rules = await listLightsailFirewallRules(env, machine);
  const existing = rules.find(rule => rule.key === key);
  if (!existing) {
    throw new AwsRequestError("規則已不存在或已變更，請重新載入。", 409);
  }
  await lightsailQuery(machine.region, env, "CloseInstancePublicPorts", {
    instanceName: machine.instanceId,
    portInfo: toPortInfo(existing),
  });
  return { deleted: existing };
}

/**
 * 編輯一條規則：讀取目前全部規則 → 以新規則取代指定鍵 → PutInstancePublicPorts。
 * 其他規則（含 CIDR 別名）完整保留；原規則的 cidrListAliases 未指定時沿用。
 */
export async function updateLightsailFirewallRule(env, machine, key, input) {
  const rules = await listLightsailFirewallRules(env, machine);
  const existing = rules.find(rule => rule.key === key);
  if (!existing) {
    throw new AwsRequestError("規則已不存在或已變更，請重新載入。", 409);
  }
  const rawInput = { ...(input && typeof input === "object" ? input : {}) };
  if (rawInput.cidrListAliases === undefined && existing.cidrListAliases.length > 0) {
    rawInput.cidrListAliases = existing.cidrListAliases;
  }
  const nextRule = normalizeLightsailRuleInput(rawInput);
  const portInfos = rules
    .filter(rule => rule.key !== key)
    .map(rule => toPortInfo(rule));
  portInfos.push(toPortInfo(nextRule));
  await lightsailQuery(machine.region, env, "PutInstancePublicPorts", {
    instanceName: machine.instanceId,
    portInfos,
  });
  return { key: lightsailRuleKey(nextRule), rule: nextRule };
}
