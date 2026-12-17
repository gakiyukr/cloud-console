// Lightsail 防火牆（一鍵全開）。
// Lightsail 每個執行個體有獨立的 IPv4 與 IPv6 公網防火牆：只支援「允許」入站
// 規則、出站一律允許，且只作用於公網 IP 的入站流量（私人 IP 不受控管）。
// PutInstancePublicPorts 會以請求中的 portInfos 完整取代目前規則，因此
// 「全開」等於送出單一 protocol=all、埠 0–65535、來源 0.0.0.0/0 的規則；
// 已啟用 IPv6（dualstack）時同一條規則再帶 ipv6Cidrs ::/0。
import { AwsRequestError, lightsailQuery } from "./aws-lightsail.js";

const ALL_PORTS_FROM = 0;
const ALL_PORTS_TO = 65535;
const ACCESS_PROTOCOL_ALL = "all";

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
