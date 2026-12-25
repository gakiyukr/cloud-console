'use client'

// 機器表格：EC2 與 Lightsail 總覽共用。差異只在平台相關的動作——
// Lightsail 另提供「開防火牆」（一鍵全開），EC2 的規則管理在 Security Group 頁；
// Wavelength 只存在於 EC2。電源操作、IPv6、防火牆、換 IP、終止的確認流程由
// 頁面持有（各平台頁面需要自己的對話框文案），本元件只負責呈現與觸發回呼。
import { useState } from "react";
import { Loader2, Play, RefreshCw, RotateCw, Shield, Square, Trash2, Wifi, Globe, ListChecks } from "lucide-react";
import { Chip } from "@/components/chip";
import { regionLabel } from "@/lib/regions";
import { Button } from "@heroui/react/button";
import { Modal } from "@heroui/react/modal";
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
  const [actionTarget, setActionTarget] = useState<MachineRow | null>(null);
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

  // 先關閉操作彈窗，再讓頁面自己的確認框接手，避免兩層 Modal 疊在一起。
  function runAction(callback: (machine: MachineRow) => void) {
    const target = actionTarget;
    if (!target) return;
    setActionTarget(null);
    window.setTimeout(() => callback(target), 0);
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
    <>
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
                    <Button
                      size="sm"
                      variant="secondary"
                      isDisabled={refreshing || actionPendingId !== null}
                      onPress={() => setActionTarget(machine)}
                    >
                      操作
                    </Button>
                  </Table.Cell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table.Content>
        </Table.ScrollContainer>
      </Table.Root>
    </NoSsr>

    <Modal.Root isOpen={actionTarget !== null} onOpenChange={open => { if (!open) setActionTarget(null); }}>
      <Modal.Backdrop>
        <Modal.Container size="sm" placement="center">
          <Modal.Dialog>
            <Modal.Header>
              <Modal.Heading>{actionTarget?.name || actionTarget?.instanceId || "機器"} · 操作</Modal.Heading>
            </Modal.Header>
            <Modal.Body className="grid gap-4">
              {actionTarget ? (
                <>
                  <div className="flex flex-wrap items-center gap-2 text-xs text-muted">
                    <span className="font-mono">{actionTarget.instanceId}</span>
                    <span>·</span>
                    <span>{regionLabel(actionTarget.region)}</span>
                    <Chip variant={stateBadgeVariant(actionTarget.state)} size="sm">
                      {stateLabel(actionTarget.state)}
                    </Chip>
                  </div>

                  <div className="grid gap-1.5">
                    <p className="text-xs font-medium text-muted">電源</p>
                    {actionTarget.state !== "running" ? (
                      <Button
                        className="w-full justify-start"
                        variant="primary"
                        isDisabled={actionPendingId === actionTarget.id}
                        onPress={() => runAction(actions.onStart)}
                      >
                        <Play aria-hidden size={16} className="mr-2" />
                        啟動
                      </Button>
                    ) : (
                      <>
                        <Button className="w-full justify-start" variant="secondary" isDisabled={actionPendingId === actionTarget.id} onPress={() => runAction(actions.onReboot)}>
                          <RotateCw aria-hidden size={16} className="mr-2" />
                          重啟
                        </Button>
                        <Button className="w-full justify-start" variant="secondary" isDisabled={actionPendingId === actionTarget.id} onPress={() => runAction(actions.onStop)}>
                          <Square aria-hidden size={16} className="mr-2" />
                          關閉
                        </Button>
                      </>
                    )}
                  </div>

                  {actionTarget.state === "running" && (showRebootIp || showIpv6 || showFirewall || showManageFirewall) ? (
                    <div className="grid gap-1.5">
                      <p className="text-xs font-medium text-muted">網路與防火牆</p>
                      {showRebootIp ? (
                        <Button className="w-full justify-start" variant="secondary" isDisabled={actionPendingId !== null || busyPending} onPress={() => runAction(actions.onRebootIp!)}>
                          <Globe aria-hidden size={16} className="mr-2" />
                          更換公網 IP
                        </Button>
                      ) : null}
                      {showIpv6 && !actionTarget.isWavelength ? (
                        <Button className="w-full justify-start" variant="secondary" isDisabled={actionPendingId !== null || busyPending} onPress={() => runAction(actions.onIpv6!)}>
                          <Wifi aria-hidden size={16} className="mr-2" />
                          開通 IPv6
                        </Button>
                      ) : null}
                      {showFirewall ? (
                        <Button className="w-full justify-start" variant="secondary" isDisabled={actionPendingId !== null || busyPending} onPress={() => runAction(actions.onOpenFirewall!)}>
                          <Shield aria-hidden size={16} className="mr-2" />
                          開放防火牆
                        </Button>
                      ) : null}
                      {showManageFirewall ? (
                        <Button className="w-full justify-start" variant="secondary" isDisabled={actionPendingId !== null || busyPending} onPress={() => runAction(actions.onManageFirewall!)}>
                          <ListChecks aria-hidden size={16} className="mr-2" />
                          管理防火牆規則
                        </Button>
                      ) : null}
                    </div>
                  ) : null}

                  <div className="grid gap-1.5 border-t border-divider pt-3">
                    <Button
                      className="w-full justify-start"
                      variant="secondary"
                      isDisabled={refreshing}
                      onPress={() => { setActionTarget(null); window.setTimeout(onRefresh, 0); }}
                    >
                      <RefreshCw aria-hidden size={16} className="mr-2" />
                      重新整理狀態
                    </Button>
                    <Button className="w-full justify-start" variant="danger" isDisabled={actionPendingId === actionTarget.id} onPress={() => runAction(actions.onTerminate)}>
                      <Trash2 aria-hidden size={16} className="mr-2" />
                      終止執行個體
                    </Button>
                  </div>
                </>
              ) : null}
            </Modal.Body>
            <Modal.Footer>
              <Button variant="secondary" className="w-full" onPress={() => setActionTarget(null)}>關閉</Button>
            </Modal.Footer>
          </Modal.Dialog>
        </Modal.Container>
      </Modal.Backdrop>
    </Modal.Root>
    </>
  );
}
