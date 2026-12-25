'use client'

// 機器表格：EC2 與 Lightsail 總覽共用。差異只在平台相關的動作——
// Lightsail 另提供「開防火牆」（一鍵全開），EC2 的規則管理在 Security Group 頁；
// Wavelength 只存在於 EC2。電源操作、IPv6、防火牆、換 IP、終止的確認流程由
// 頁面持有（各平台頁面需要自己的對話框文案），本元件只負責呈現與觸發回呼。
import { Loader2 } from "lucide-react";
import { Chip } from "@/components/chip";
import { regionLabel } from "@/lib/regions";
import { Dropdown } from "@heroui/react/dropdown";
import { Table } from "@/components/table-lazy";
import { NoSsr } from "@/components/no-ssr";
import { copyToClipboard, stateBadgeVariant, stateLabel } from "@/lib/machine-display";

export interface MachineRow {
  id: number
  region: string
  instanceId: string
  name: string
  platform: string
  isWavelength: boolean
  state: string | null
  publicIpAddress: string | null
  publicDnsName: string | null
  ipv6Address: string | null
  ddnsHostnames: string[]
  awsAccountId: number | null
  awsAccountName: string | null
}

export interface MachineTableActions {
  onStart: (machine: MachineRow) => void
  onStop: (machine: MachineRow) => void
  onReboot: (machine: MachineRow) => void
  onRebootIp?: (machine: MachineRow) => void
  onIpv6?: (machine: MachineRow) => void
  onOpenFirewall?: (machine: MachineRow) => void
  onManageFirewall?: (machine: MachineRow) => void
  onTerminate: (machine: MachineRow) => void
}

interface MachineTableProps {
  machines: MachineRow[]
  loading: boolean
  refreshing: boolean
  actionPendingId: number | null
  /** 是否有長時間操作進行中（換 IP／IPv6），暫停其他列的動作 */
  busyPending: boolean
  /** 平台：決定顯示哪些動作（lightsail 不顯示「更換 IP」） */
  platform: "ec2" | "lightsail"
  emptyText: string
  onRefresh: () => void
  actions: MachineTableActions
}

/** 可點擊複製的等寬文字；空值顯示破折號。 */
function CopyableCell({ value, maxWidthClass = "" }: { value: string | null; maxWidthClass?: string }) {
  if (!value) {
    return <span className="text-muted">—</span>;
  }
  return (
    <div className={`min-w-0 ${maxWidthClass}`}>
      <button
        type="button"
        title={`${value}（點擊複製）`}
        className="line-clamp-1 w-full text-left font-mono text-xs underline-offset-4 hover:underline"
        onClick={() => copyToClipboard(value)}
      >
        {value}
      </button>
    </div>
  );
}

export function MachineTable({
  machines,
  loading,
  refreshing,
  actionPendingId,
  busyPending,
  platform,
  emptyText,
  onRefresh,
  actions,
}: MachineTableProps) {
  // 後端 /api/machines/:id/reboot-ip 已同時支援 EC2 與 Lightsail；
  // Lightsail 由 rotateLightsailPublicIp 處理動態 IP 與 Static IP 重配。
  const showRebootIp = Boolean(actions.onRebootIp);
  const showIpv6 = Boolean(actions.onIpv6);
  // 一鍵開全部防火牆與規則管理僅 Lightsail；EC2 規則在 /security-groups。
  const showFirewall = platform === "lightsail" && Boolean(actions.onOpenFirewall);
  const showManageFirewall = platform === "lightsail" && Boolean(actions.onManageFirewall);
  const actionsWidthClass = "w-[90px]";
  const actionsCellClass = `${actionsWidthClass} sticky right-0 z-10 bg-[var(--surface)]`;
  const actionsHeaderClass = "sticky right-0 z-20 bg-[var(--default)]";
  const tableMinWidthClass = "min-w-[1580px]";

  function handleAction(key: string, machine: MachineRow) {
    switch (key) {
      case "refresh":
        onRefresh();
        break;
      case "start":
        actions.onStart(machine);
        break;
      case "stop":
        actions.onStop(machine);
        break;
      case "reboot":
        actions.onReboot(machine);
        break;
      case "reboot-ip":
        actions.onRebootIp?.(machine);
        break;
      case "ipv6":
        actions.onIpv6?.(machine);
        break;
      case "firewall":
        actions.onOpenFirewall?.(machine);
        break;
      case "rules":
        actions.onManageFirewall?.(machine);
        break;
      case "terminate":
        actions.onTerminate(machine);
        break;
    }
  }

  if (loading) {
    return (
      <div className="flex items-center justify-center py-12 text-muted">
        <Loader2 aria-hidden size={20} className="mr-2 animate-spin" />
        載入中…
      </div>
    );
  }
  if (machines.length === 0) {
    return <p className="py-12 text-center text-muted">{emptyText}</p>;
  }

  const showIpv6Column = machines.some(machine => !machine.isWavelength);

  return (
    <NoSsr>
      <Table.Root>
        <Table.ScrollContainer>
          {/* table-fixed + 每欄固定寬度：避免 auto layout 在窄螢幕把名稱、
              地區、狀態壓成折行，也避免寬螢幕把留白拉散。總寬小於容器時
              由 ScrollContainer 橫向捲動。 */}
          <Table.Content aria-label="機器清單" className={`${tableMinWidthClass} table-fixed`}>
            <Table.Header>
              <Table.Column isRowHeader className="w-[280px]">名稱</Table.Column>
              <Table.Column className="w-[160px]">地區</Table.Column>
              <Table.Column className="w-[160px]">AWS 帳號</Table.Column>
              <Table.Column className="w-[100px]">狀態</Table.Column>
              <Table.Column className="w-[130px]">公網 IP</Table.Column>
              {showIpv6Column ? <Table.Column className="w-[190px]">IPv6</Table.Column> : null}
              <Table.Column className="w-[250px]">DNS</Table.Column>
              <Table.Column className="w-[220px]">DDNS</Table.Column>
              <Table.Column className={actionsHeaderClass}>操作</Table.Column>
            </Table.Header>
            <Table.Body>
              {machines.map(machine => (
                <Table.Row id={String(machine.id)} key={machine.id}>
                  <Table.Cell>
                    <div className="flex min-w-0 items-center gap-2">
                      <span className="min-w-0 flex-1 truncate font-mono font-medium" title={machine.instanceId}>
                        {machine.instanceId}
                      </span>
                      {machine.isWavelength ? (
                        <Chip variant="secondary" size="sm">Wavelength</Chip>
                      ) : null}
                    </div>
                    <div className="truncate text-xs text-muted" title={machine.name || undefined}>
                      {machine.name || "—"}
                    </div>
                  </Table.Cell>
                  <Table.Cell className="overflow-hidden">
                    <span className="block truncate font-mono text-xs" title={regionLabel(machine.region)}>{regionLabel(machine.region)}</span>
                  </Table.Cell>
                  <Table.Cell>
                    <span
                      className="block max-w-full truncate text-xs"
                      title={machine.awsAccountName || "未關聯"}
                    >
                      {machine.awsAccountName || "未關聯"}
                    </span>
                  </Table.Cell>
                  <Table.Cell>
                    <Chip variant={stateBadgeVariant(machine.state)} size="sm">
                      {stateLabel(machine.state)}
                    </Chip>
                  </Table.Cell>
                  <Table.Cell>
                    {machine.publicIpAddress ? (
                      <button
                        type="button"
                        title="點擊複製"
                        className="whitespace-nowrap font-mono text-xs underline-offset-4 hover:underline"
                        onClick={() => copyToClipboard(machine.publicIpAddress!)}
                      >
                        {machine.publicIpAddress}
                      </button>
                    ) : (
                      <span className="text-muted">—</span>
                    )}
                  </Table.Cell>
                  {showIpv6Column ? (
                    <Table.Cell className="overflow-hidden">
                      <CopyableCell value={machine.isWavelength ? null : machine.ipv6Address} />
                    </Table.Cell>
                  ) : null}
                  <Table.Cell className="overflow-hidden">
                    <CopyableCell value={machine.publicDnsName} />
                  </Table.Cell>
                  <Table.Cell className="overflow-hidden">
                    {machine.ddnsHostnames?.length ? (
                      <div className="min-w-0">
                        <span className="line-clamp-1 w-full text-left font-mono text-xs" title={machine.ddnsHostnames.join("、")}>
                          {machine.ddnsHostnames.join("、")}
                        </span>
                      </div>
                    ) : (
                      <span className="text-muted">—</span>
                    )}
                  </Table.Cell>
                  <Table.Cell className={actionsCellClass}>
                    <Dropdown.Root>
                      <Dropdown.Trigger
                        isDisabled={refreshing || actionPendingId !== null}
                        className="inline-flex h-8 items-center justify-center rounded-md border border-divider bg-default px-3 text-xs font-medium text-default-foreground hover:bg-default/80"
                      >
                        操作
                      </Dropdown.Trigger>
                      <Dropdown.Popover>
                        <Dropdown.Menu>
                          <Dropdown.Item id="refresh" isDisabled={refreshing} onAction={() => handleAction("refresh", machine)}>重新整理狀態</Dropdown.Item>
                          {machine.state !== "running" ? (
                            <Dropdown.Item id="start" isDisabled={actionPendingId === machine.id} onAction={() => handleAction("start", machine)}>啟動</Dropdown.Item>
                          ) : (
                            <>
                              <Dropdown.Item id="reboot" isDisabled={actionPendingId === machine.id} onAction={() => handleAction("reboot", machine)}>重啟</Dropdown.Item>
                              {showRebootIp ? (
                                <Dropdown.Item id="reboot-ip" isDisabled={actionPendingId !== null || busyPending} onAction={() => handleAction("reboot-ip", machine)}>更換 IP</Dropdown.Item>
                              ) : null}
                              {showIpv6 && !machine.isWavelength ? (
                                <Dropdown.Item id="ipv6" isDisabled={actionPendingId !== null || busyPending} onAction={() => handleAction("ipv6", machine)}>IPv6</Dropdown.Item>
                              ) : null}
                              {showFirewall ? (
                                <Dropdown.Item id="firewall" isDisabled={actionPendingId !== null || busyPending} onAction={() => handleAction("firewall", machine)}>開防火牆</Dropdown.Item>
                              ) : null}
                              {showManageFirewall ? (
                                <Dropdown.Item id="rules" isDisabled={actionPendingId !== null || busyPending} onAction={() => handleAction("rules", machine)}>防火牆規則</Dropdown.Item>
                              ) : null}
                              <Dropdown.Item id="stop" isDisabled={actionPendingId === machine.id} onAction={() => handleAction("stop", machine)}>關閉</Dropdown.Item>
                            </>
                          )}
                          <Dropdown.Item id="terminate" isDisabled={actionPendingId === machine.id} className="text-danger" onAction={() => handleAction("terminate", machine)}>
                            終止
                          </Dropdown.Item>
                        </Dropdown.Menu>
                      </Dropdown.Popover>
                    </Dropdown.Root>
                  </Table.Cell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table.Content>
        </Table.ScrollContainer>
      </Table.Root>
    </NoSsr>
  );
}
