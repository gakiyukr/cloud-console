'use client'

// 網頁版 AWS CLI：以儲存帳號的解密憑證在伺服器執行 aws 子進程，
// 輸出以 SSE 即時串流；每筆指令後端都會寫入操作日誌。
// 憑證僅注入子進程環境變數，不會傳回瀏覽器。
import { useCallback, useEffect, useRef, useState } from "react";
import { Copy, Loader2, Play, Square, Trash2 } from "lucide-react";
import { Button } from "@heroui/react/button";
import { Card } from "@heroui/react/card";
import { Input } from "@heroui/react/input";
import { Chip } from "@/components/chip";
import { CustomSelect } from "@/components/ui/select";
import { Label } from "@/components/ui/label";
import { apiFetch, readError, readJson, toastDanger } from "@/lib/api-client";
import { readDeploymentStream } from "@/lib/deployment-stream";
import { copyToClipboard } from "@/lib/machine-display";

interface AwsAccountOption {
  id: number
  name: string
  accessKeyHint?: string
  isDefault?: boolean
  enabled?: boolean
}

interface CliResult {
  exitCode: number
  durationMs: number
  truncated: boolean
}

interface CliHistoryEntry {
  command: string
  exitCode: number
}

const EXAMPLE_COMMANDS = [
  "sts get-caller-identity",
  "ec2 describe-instances --max-items 5",
  "s3 ls",
];

const MAX_OUTPUT_LINES = 5000;
/** 對齊後端的子進程硬逾時（5 分鐘）：逾時前連線不應因靜默被判死。 */
const CLI_IDLE_TIMEOUT_MS = 300_000;

export default function AwsCliPage() {
  const [accounts, setAccounts] = useState<AwsAccountOption[]>([]);
  const [accountId, setAccountId] = useState("");
  const [region, setRegion] = useState("us-east-1");
  const [regionOptions, setRegionOptions] = useState<string[]>([]);
  const [command, setCommand] = useState("");
  const [running, setRunning] = useState(false);
  const [lines, setLines] = useState<string[]>([]);
  const [result, setResult] = useState<CliResult | null>(null);
  const [history, setHistory] = useState<CliHistoryEntry[]>([]);
  const abortRef = useRef<AbortController | null>(null);
  const outputRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    let cancelled = false;
    void (async () => {
      try {
        const response = await apiFetch("/api/accounts");
        if (!response.ok) throw new Error(await readError(response));
        const payload = await readJson<{ accounts?: AwsAccountOption[] }>(response);
        if (cancelled) return;
        const list = (payload.accounts ?? []).filter(account => account.enabled !== false);
        setAccounts(list);
        const preferred = list.find(account => account.isDefault) ?? list[0];
        if (preferred) setAccountId(String(preferred.id));
      } catch (error) {
        toastDanger(error instanceof Error ? error.message : "載入 AWS 帳號失敗");
      }
    })();
    return () => { cancelled = true; };
  }, []);

  // 區域建議來自帳號的 EC2 區域快取；失敗時靜默（自由輸入仍可用）。
  useEffect(() => {
    if (!accountId) {
      setRegionOptions([]);
      return;
    }
    let cancelled = false;
    void (async () => {
      try {
        const response = await apiFetch(`/api/accounts/${accountId}/regions/cache?platform=ec2`);
        if (!response.ok) return;
        const payload = await readJson<{ regions?: string[] }>(response);
        if (!cancelled) setRegionOptions(payload.regions ?? []);
      } catch {
        /* 區域建議為選用功能，失敗不打擾使用者 */
      }
    })();
    return () => { cancelled = true; };
  }, [accountId]);

  const appendLines = useCallback((newLines: string[]) => {
    setLines(previous => {
      const merged = [...previous, ...newLines];
      return merged.length > MAX_OUTPUT_LINES ? merged.slice(merged.length - MAX_OUTPUT_LINES) : merged;
    });
  }, []);

  useEffect(() => {
    const node = outputRef.current;
    if (node) node.scrollTop = node.scrollHeight;
  }, [lines]);

  const run = useCallback(async () => {
    if (running) return;
    const trimmed = command.trim();
    if (!trimmed) {
      toastDanger("請輸入要執行的 AWS CLI 指令");
      return;
    }
    if (!accountId) {
      toastDanger("請先選擇 AWS 帳號");
      return;
    }
    const controller = new AbortController();
    abortRef.current = controller;
    setRunning(true);
    setResult(null);
    appendLines([`$ aws ${trimmed}`]);
    try {
      const response = await apiFetch("/api/aws-cli", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ accountId: Number(accountId), region: region.trim(), command: trimmed }),
        signal: controller.signal,
      });
      const payload = await readDeploymentStream(
        response,
        {
          onProgress: (_label, details) => {
            if (typeof details?.message === "string" && details.message) appendLines([details.message]);
          },
          stageLabels: {},
        },
        { idleTimeoutMs: CLI_IDLE_TIMEOUT_MS },
      );
      const exitCode = Number(payload.exit_code ?? -1);
      const durationMs = Number(payload.duration_ms ?? 0);
      const truncated = payload.truncated === true;
      setResult({ exitCode, durationMs, truncated });
      if (truncated) appendLines(["（輸出超過伺服器上限，已截斷）"]);
      appendLines([`（結束碼 ${exitCode}，耗時 ${(durationMs / 1000).toFixed(1)} 秒）`]);
      setHistory(previous => [{ command: trimmed, exitCode }, ...previous].slice(0, 20));
    } catch (error) {
      if (error instanceof DOMException && error.name === "AbortError") {
        appendLines(["（已停止）"]);
      } else {
        const message = error instanceof Error ? error.message : "指令執行失敗";
        appendLines([`✗ ${message}`]);
        toastDanger(message);
      }
    } finally {
      setRunning(false);
      abortRef.current = null;
    }
  }, [running, command, accountId, region, appendLines]);

  const stop = useCallback(() => {
    abortRef.current?.abort();
  }, []);

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold">AWS CLI</h1>
          <p className="text-sm text-muted">以儲存帳號的憑證執行 aws 指令，輸出即時串流</p>
        </div>
        <div className="flex flex-wrap items-end gap-2">
          <div className="w-56">
            <CustomSelect
              id="aws-cli-account"
              value={accountId}
              options={accounts.map(account => ({
                value: String(account.id),
                label: account.accessKeyHint ? `${account.name}（····${account.accessKeyHint}）` : account.name,
              }))}
              onChange={value => setAccountId(value)}
            />
          </div>
          <div className="grid w-44 gap-1">
            <Label htmlFor="aws-cli-region">區域</Label>
            <Input
              id="aws-cli-region"
              value={region}
              list="aws-cli-region-options"
              onChange={event => setRegion(event.target.value)}
              isDisabled={running}
            />
            <datalist id="aws-cli-region-options">
              {regionOptions.map(option => <option key={option} value={option} />)}
            </datalist>
          </div>
        </div>
      </div>

      <Card>
        <Card.Content className="grid gap-3 p-4">
          <div className="flex items-stretch gap-2">
            <span className="inline-flex shrink-0 items-center rounded-md bg-[var(--default-soft)] px-3 font-mono text-sm">
              aws
            </span>
            <Input
              id="aws-cli-command"
              className="flex-1 font-mono"
              placeholder="sts get-caller-identity"
              value={command}
              onChange={event => setCommand(event.target.value)}
              onKeyDown={event => {
                if (event.key === "Enter" && !running) void run();
              }}
              isDisabled={running}
              aria-label="AWS CLI 指令"
            />
            <Button onPress={() => void run()} isDisabled={running || !command.trim()}>
              {running ? <Loader2 aria-hidden size={14} className="animate-spin" /> : <Play aria-hidden size={14} />}
              執行
            </Button>
            {running && (
              <Button variant="secondary" onPress={stop}>
                <Square aria-hidden size={14} />
                停止
              </Button>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-2 text-xs text-default-500">
            <span>範例：</span>
            {EXAMPLE_COMMANDS.map(example => (
              <button
                key={example}
                type="button"
                className="rounded-md border px-2 py-1 font-mono transition-colors hover:bg-[var(--default-soft)] disabled:opacity-50"
                onClick={() => setCommand(example)}
                disabled={running}
              >
                {example}
              </button>
            ))}
          </div>
          {history.length > 0 && (
            <div className="flex flex-wrap items-center gap-1 text-xs text-default-500">
              <span>最近執行：</span>
              {history.map(entry => (
                <button
                  key={`${entry.command}-${entry.exitCode}`}
                  type="button"
                  className="rounded-md border px-2 py-1 font-mono transition-colors hover:bg-[var(--default-soft)] disabled:opacity-50"
                  onClick={() => setCommand(entry.command)}
                  disabled={running}
                  title={`結束碼 ${entry.exitCode}`}
                >
                  {entry.command}
                </button>
              ))}
            </div>
          )}
        </Card.Content>
      </Card>

      <Card>
        <Card.Header>
          <div className="flex w-full items-center justify-between">
            <Card.Title>輸出</Card.Title>
            <div className="flex items-center gap-1">
              <Button
                size="sm"
                variant="ghost"
                isDisabled={lines.length === 0}
                onPress={() => copyToClipboard(lines.join("\n"))}
              >
                <Copy aria-hidden size={14} />
                複製
              </Button>
              <Button
                size="sm"
                variant="ghost"
                isDisabled={lines.length === 0 || running}
                onPress={() => {
                  setLines([]);
                  setResult(null);
                }}
              >
                <Trash2 aria-hidden size={14} />
                清除
              </Button>
            </div>
          </div>
        </Card.Header>
        <Card.Content className="p-0">
          <div ref={outputRef} className="max-h-[60vh] overflow-auto rounded-b-xl bg-zinc-950 p-4">
            <pre className="whitespace-pre-wrap break-all font-mono text-xs leading-relaxed text-zinc-200">
              {lines.length === 0 ? "尚無輸出。輸入指令後按 Enter 執行。" : lines.join("\n")}
            </pre>
          </div>
        </Card.Content>
      </Card>

      {result && (
        <div className="flex flex-wrap items-center gap-2">
          <Chip variant="soft">
            結束碼 {result.exitCode}｜耗時 {(result.durationMs / 1000).toFixed(1)} 秒{result.truncated ? "｜輸出已截斷" : ""}
          </Chip>
        </div>
      )}
    </div>
  );
}
