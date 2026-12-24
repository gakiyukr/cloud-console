// OCI Cloud Agent（Run Command）：主機防火牆清理與 root 密碼設定。
package oci

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/computeinstanceagent"
	"github.com/oracle/oci-go-sdk/v65/core"
)

type AgentCommandResult struct {
	CommandID string `json:"commandId"`
	Output    string `json:"output"`
}

var rootPasswordPattern = regexp.MustCompile(`^[A-Za-z0-9!@#$%^&*._+-]{8,64}$`)

// OpenInstanceSecurityList 由執行個體主要 VNIC 找到子網安全清單並全開。
func (p *Provider) OpenInstanceSecurityList(ctx context.Context, region, compartment, instanceID string) ([]string, []string, error) {
	vnic, err := p.primaryVNIC(ctx, region, compartment, instanceID)
	if err != nil {
		return nil, nil, err
	}
	if vnic.SubnetID == "" {
		return nil, nil, fmt.Errorf("VNIC 缺少 subnet 資訊，無法設定防火牆")
	}
	client, err := core.NewVirtualNetworkClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return nil, nil, err
	}
	subnet, err := client.GetSubnet(ctx, core.GetSubnetRequest{SubnetId: common.String(vnic.SubnetID)})
	if err != nil {
		return nil, nil, err
	}
	if len(subnet.SecurityListIds) == 0 {
		return nil, nil, fmt.Errorf("找不到子網的安全清單，無法設定雲層防火牆")
	}
	return p.openSecurityList(ctx, region, subnet.SecurityListIds[0])
}

// CleanHostFirewall 透過 Cloud Agent 清理主機端 iptables REJECT 規則。
func (p *Provider) CleanHostFirewall(ctx context.Context, region, compartment, instanceID string) (*AgentCommandResult, error) {
	return p.runAgentCommand(ctx, region, compartment, instanceID, cleanIptablesScript,
		"oci-console-clean-iptables", 60)
}

// SetRootPassword 透過 Cloud Agent 設定 root 密碼並允許密碼登入。
func (p *Provider) SetRootPassword(ctx context.Context, region, compartment, instanceID, password string) (*AgentCommandResult, error) {
	if !rootPasswordPattern.MatchString(password) {
		return nil, fmt.Errorf("root 密碼只允許字母、數字與 !@#$%%^&*._+-，長度 8-64")
	}
	script := fmt.Sprintf(setRootPasswordScript, password)
	return p.runAgentCommand(ctx, region, compartment, instanceID, script, "oci-console-set-root-password", 60)
}

func (p *Provider) runAgentCommand(ctx context.Context, region, compartment, instanceID, script, displayName string, timeoutSeconds int) (*AgentCommandResult, error) {
	client, err := computeinstanceagent.NewComputeInstanceAgentClientWithConfigurationProvider(p.configProvider(region))
	if err != nil {
		return nil, err
	}
	created, err := client.CreateInstanceAgentCommand(ctx, computeinstanceagent.CreateInstanceAgentCommandRequest{
		CreateInstanceAgentCommandDetails: computeinstanceagent.CreateInstanceAgentCommandDetails{
			CompartmentId:             common.String(compartment),
			ExecutionTimeOutInSeconds: common.Int(timeoutSeconds),
			DisplayName:               common.String(displayName),
			Target:                    &computeinstanceagent.InstanceAgentCommandTarget{InstanceId: common.String(instanceID)},
			Content: &computeinstanceagent.InstanceAgentCommandContent{
				Source: computeinstanceagent.InstanceAgentCommandSourceViaTextDetails{Text: common.String(script)},
				Output: computeinstanceagent.InstanceAgentCommandOutputViaTextDetails{},
			},
		},
	})
	if err != nil {
		return nil, err
	}
	commandID := strValue(created.Id)
	if commandID == "" {
		return nil, fmt.Errorf("建立 Cloud Agent 指令失敗：未回傳指令 OCID")
	}
	for attempt := 1; attempt <= 15; attempt++ {
		execution, err := client.GetInstanceAgentCommandExecution(ctx, computeinstanceagent.GetInstanceAgentCommandExecutionRequest{
			InstanceAgentCommandId: common.String(commandID),
			InstanceId:             common.String(instanceID),
		})
		if err != nil {
			// Agent 尚未向中心回報時前幾次可能 404。
			if attempt <= 3 {
				time.Sleep(3 * time.Second)
				continue
			}
			return nil, err
		}
		output := ""
		exitCode := 0
		if execution.Content != nil {
			if text, ok := execution.Content.(computeinstanceagent.InstanceAgentCommandExecutionOutputViaTextDetails); ok {
				output = strValue(text.Text)
			}
			if output == "" {
				output = strValue(execution.Content.GetMessage())
			}
			if code := execution.Content.GetExitCode(); code != nil {
				exitCode = *code
			}
		}
		switch execution.LifecycleState {
		case computeinstanceagent.InstanceAgentCommandExecutionLifecycleStateSucceeded:
			if exitCode != 0 {
				return nil, fmt.Errorf("主機端腳本執行失敗（離開代碼：%d）：%s", exitCode, output)
			}
			if output == "" {
				output = "指令執行成功"
			}
			return &AgentCommandResult{CommandID: commandID, Output: output}, nil
		case computeinstanceagent.InstanceAgentCommandExecutionLifecycleStateFailed:
			return nil, fmt.Errorf("Cloud Agent 執行失敗：%s", output)
		case computeinstanceagent.InstanceAgentCommandExecutionLifecycleStateTimedOut:
			return nil, fmt.Errorf("Cloud Agent 執行逾時（主機端未能在時限內完成）")
		case computeinstanceagent.InstanceAgentCommandExecutionLifecycleStateCanceled:
			return nil, fmt.Errorf("Cloud Agent 指令已被取消")
		}
		time.Sleep(3 * time.Second)
	}
	return nil, fmt.Errorf("等待 Cloud Agent 執行結果逾時，請至 OCI 主控台或稍後於主機端確認狀態")
}

const cleanIptablesScript = `#!/bin/bash
set -u

echo "==> [oci-console] 開始清理主機端 iptables REJECT 規則..."

if [ "$(id -u)" -eq 0 ]; then
  SUDO=""
elif command -v sudo >/dev/null 2>&1; then
  SUDO="sudo -n"
else
  SUDO=""
fi

if [ -f /etc/iptables/rules.v4 ]; then
  echo "偵測到 /etc/iptables/rules.v4，註解 REJECT 規則..."
  $SUDO sed -i -E 's/^([[:space:]]*)(-A[[:space:]]+(INPUT|FORWARD)[[:space:]]+.*-j[[:space:]]+REJECT.*)/#\1\2/' /etc/iptables/rules.v4 || true
  if command -v iptables-restore >/dev/null 2>&1; then
    $SUDO iptables-restore < /etc/iptables/rules.v4 || true
  fi
fi

if [ -f /etc/iptables/rules.v6 ]; then
  echo "偵測到 /etc/iptables/rules.v6，註解 IPv6 REJECT 規則..."
  $SUDO sed -i -E 's/^([[:space:]]*)(-A[[:space:]]+(INPUT|FORWARD)[[:space:]]+.*-j[[:space:]]+REJECT.*)/#\1\2/' /etc/iptables/rules.v6 || true
  if command -v ip6tables-restore >/dev/null 2>&1; then
    $SUDO ip6tables-restore < /etc/iptables/rules.v6 || true
  fi
fi

if command -v netfilter-persistent >/dev/null 2>&1; then
  $SUDO netfilter-persistent reload 2>/dev/null || true
fi

if [ -f /etc/sysconfig/iptables ]; then
  echo "偵測到 /etc/sysconfig/iptables，註解 REJECT 規則..."
  $SUDO sed -i -E 's/^([[:space:]]*)(-A[[:space:]]+(INPUT|FORWARD)[[:space:]]+.*-j[[:space:]]+REJECT.*)/#\1\2/' /etc/sysconfig/iptables || true
  if command -v iptables-restore >/dev/null 2>&1; then
    $SUDO iptables-restore < /etc/sysconfig/iptables || true
  fi
fi

if [ -f /etc/sysconfig/ip6tables ]; then
  echo "偵測到 /etc/sysconfig/ip6tables，註解 IPv6 REJECT 規則..."
  $SUDO sed -i -E 's/^([[:space:]]*)(-A[[:space:]]+(INPUT|FORWARD)[[:space:]]+.*-j[[:space:]]+REJECT.*)/#\1\2/' /etc/sysconfig/ip6tables || true
  if command -v ip6tables-restore >/dev/null 2>&1; then
    $SUDO ip6tables-restore < /etc/sysconfig/ip6tables || true
  fi
fi

if command -v firewall-cmd >/dev/null 2>&1 && systemctl is-active --quiet firewalld 2>/dev/null; then
  echo "偵測到 firewalld 運行中，將預設區域調整為 trusted..."
  $SUDO firewall-cmd --set-default-zone=trusted 2>/dev/null || true
  $SUDO firewall-cmd --reload 2>/dev/null || true
fi

for table in iptables ip6tables; do
  if command -v "$table" >/dev/null 2>&1; then
    for chain in INPUT FORWARD; do
      max_loops=30
      while [ $max_loops -gt 0 ]; do
        max_loops=$((max_loops - 1))
        line_num=$($SUDO "$table" -L "$chain" -n --line-numbers 2>/dev/null | grep -E "REJECT" | head -n 1 | awk '{print $1}')
        if [ -n "$line_num" ]; then
          echo "刪除 $table $chain 鏈中 REJECT 規則 #$line_num..."
          $SUDO "$table" -D "$chain" "$line_num" 2>/dev/null || break
        else
          break
        fi
      done
    done
  fi
done

echo "==> [oci-console] 主機端 iptables REJECT 規則清理完畢。"
`

const setRootPasswordScript = `#!/bin/bash
set -u

echo "==> [oci-console] 設定 root 密碼與 SSH 密碼登入..."

if [ "$(id -u)" -eq 0 ]; then
  SUDO=""
elif command -v sudo >/dev/null 2>&1; then
  SUDO="sudo -n"
else
  SUDO=""
fi

printf 'root:%%s\n' '%s' | $SUDO chpasswd
if [ $? -ne 0 ]; then
  echo "設定 root 密碼失敗" >&2
  exit 1
fi

SSHD_CONFIG=/etc/ssh/sshd_config
if [ -f "$SSHD_CONFIG" ]; then
  $SUDO sed -i 's/^#\?PermitRootLogin.*/PermitRootLogin yes/' "$SSHD_CONFIG" || true
  $SUDO sed -i 's/^#\?PasswordAuthentication.*/PasswordAuthentication yes/' "$SSHD_CONFIG" || true
  grep -q '^PermitRootLogin' "$SSHD_CONFIG" || echo 'PermitRootLogin yes' | $SUDO tee -a "$SSHD_CONFIG" >/dev/null
  grep -q '^PasswordAuthentication' "$SSHD_CONFIG" || echo 'PasswordAuthentication yes' | $SUDO tee -a "$SSHD_CONFIG" >/dev/null
  if command -v systemctl >/dev/null 2>&1; then
    $SUDO systemctl restart sshd 2>/dev/null || $SUDO systemctl restart ssh 2>/dev/null || true
  else
    $SUDO service sshd restart 2>/dev/null || $SUDO service ssh restart 2>/dev/null || true
  fi
fi

echo "==> [oci-console] root 密碼已更新。"
`
