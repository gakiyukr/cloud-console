import assert from "node:assert/strict";
import test from "node:test";

import {
  addLightsailFirewallRule,
  deleteLightsailFirewallRule,
  lightsailRuleKey,
  listLightsailFirewallRules,
  normalizeLightsailRuleInput,
  updateLightsailFirewallRule,
} from "../src/server/utils/lightsail-firewall.js";

const FAKE_AWS_ENV = {
  AWS_ACCESS_KEY_ID: "AKIAIOSFODNN7EXAMPLE",
  AWS_SECRET_ACCESS_KEY: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
};

const MACHINE = { region: "us-east-1", instanceId: "web" };

/** 依 X-Amz-Target 分派 Lightsail JSON API 的假回應，並記錄呼叫順序。 */
function installLightsailMock(handler) {
  const calls = [];
  const originalFetch = globalThis.fetch;
  globalThis.fetch = async (_url, init = {}) => {
    const target = String(init.headers?.["X-Amz-Target"] || "");
    const operation = target.split(".").pop() || "";
    const body = JSON.parse(String(init.body || "{}"));
    calls.push({ operation, body });
    const result = await handler(operation, body, calls);
    return new Response(JSON.stringify(result.body ?? {}), { status: result.status ?? 200 });
  };
  return {
    calls,
    restore() {
      globalThis.fetch = originalFetch;
    },
  };
}

const OPEN_SSH = {
  fromPort: 22,
  toPort: 22,
  protocol: "tcp",
  cidrs: ["0.0.0.0/0"],
  ipv6Cidrs: ["::/0"],
  cidrListAliases: [],
  state: "open",
};

const OPEN_HTTPS = {
  fromPort: 443,
  toPort: 443,
  protocol: "tcp",
  cidrs: ["203.0.113.0/24"],
  ipv6Cidrs: [],
  cidrListAliases: [],
  state: "open",
};

test("normalizeLightsailRuleInput：驗證協定、CIDR、埠範圍與預設值", () => {
  const tcp = normalizeLightsailRuleInput({
    protocol: "TCP",
    fromPort: 22,
    toPort: 22,
    cidrs: ["0.0.0.0/0", "0.0.0.0/0"],
    ipv6Cidrs: ["::/0"],
  });
  assert.deepEqual(tcp, {
    fromPort: 22,
    toPort: 22,
    protocol: "tcp",
    cidrs: ["0.0.0.0/0"],
    ipv6Cidrs: ["::/0"],
  });

  const all = normalizeLightsailRuleInput({ protocol: "all", cidrs: ["0.0.0.0/0"] });
  assert.equal(all.fromPort, 0);
  assert.equal(all.toPort, 65535);

  const icmp = normalizeLightsailRuleInput({ protocol: "icmpv6", cidrs: [], ipv6Cidrs: ["::/0"] });
  assert.equal(icmp.fromPort, -1);
  assert.equal(icmp.toPort, -1);

  assert.throws(
    () => normalizeLightsailRuleInput({ protocol: "sctp", cidrs: ["0.0.0.0/0"] }),
    error => error.statusCode === 400,
  );
  assert.throws(
    () => normalizeLightsailRuleInput({ protocol: "tcp", fromPort: 22, toPort: 22, cidrs: ["999.0.0.0/8"] }),
    error => error.statusCode === 400,
  );
  assert.throws(
    () => normalizeLightsailRuleInput({ protocol: "tcp", fromPort: 80, toPort: 22, cidrs: ["0.0.0.0/0"] }),
    error => error.statusCode === 400,
  );
  assert.throws(
    () => normalizeLightsailRuleInput({ protocol: "tcp", fromPort: 22, toPort: 22, cidrs: [] }),
    error => error.statusCode === 400,
  );
});

test("lightsailRuleKey：來源排序不影響鍵值，內容不同則鍵不同", () => {
  const a = lightsailRuleKey({ ...OPEN_SSH, cidrs: ["203.0.113.0/24", "198.51.100.0/24"] });
  const b = lightsailRuleKey({ ...OPEN_SSH, cidrs: ["198.51.100.0/24", "203.0.113.0/24"] });
  assert.equal(a, b);
  assert.notEqual(a, lightsailRuleKey({ ...OPEN_SSH, cidrs: ["198.51.100.0/24"] }));
  assert.notEqual(a, lightsailRuleKey({ ...OPEN_SSH, cidrs: ["203.0.113.0/24", "198.51.100.0/24"], ipv6Cidrs: [] }));
});

test("listLightsailFirewallRules：只回開啟規則並附穩定 key", async () => {
  const mock = installLightsailMock(operation => {
    if (operation === "GetInstancePortStates") {
      return {
        body: {
          portStates: [
            OPEN_SSH,
            OPEN_HTTPS,
            { ...OPEN_HTTPS, fromPort: 80, toPort: 80, state: "closed" },
          ],
        },
      };
    }
    return {};
  });

  try {
    const rules = await listLightsailFirewallRules(FAKE_AWS_ENV, MACHINE);
    assert.equal(rules.length, 2);
    assert.equal(rules[0].protocol, "tcp");
    assert.equal(rules[0].fromPort, 22);
    assert.equal(rules[0].key, lightsailRuleKey(OPEN_SSH));
    assert.equal(rules[1].key, lightsailRuleKey(OPEN_HTTPS));
    assert.deepEqual(mock.calls.map(call => call.operation), ["GetInstancePortStates"]);
  } finally {
    mock.restore();
  }
});

test("addLightsailFirewallRule：以 OpenInstancePublicPorts 新增單一規則", async () => {
  const mock = installLightsailMock(() => ({}));

  try {
    const result = await addLightsailFirewallRule(FAKE_AWS_ENV, MACHINE, {
      protocol: "tcp",
      fromPort: 443,
      toPort: 443,
      cidrs: ["203.0.113.0/24"],
    });
    assert.deepEqual(mock.calls.map(call => call.operation), ["OpenInstancePublicPorts"]);
    assert.deepEqual(mock.calls[0].body, {
      instanceName: "web",
      portInfo: {
        fromPort: 443,
        toPort: 443,
        protocol: "tcp",
        cidrs: ["203.0.113.0/24"],
      },
    });
    assert.equal(result.key, lightsailRuleKey({
      protocol: "tcp",
      fromPort: 443,
      toPort: 443,
      cidrs: ["203.0.113.0/24"],
      ipv6Cidrs: [],
    }));
  } finally {
    mock.restore();
  }
});

test("deleteLightsailFirewallRule：以完整 PortInfo 關閉規則；查無規則回 409", async () => {
  const mock = installLightsailMock(operation => {
    if (operation === "GetInstancePortStates") {
      return { body: { portStates: [OPEN_SSH, OPEN_HTTPS] } };
    }
    return {};
  });

  try {
    await deleteLightsailFirewallRule(FAKE_AWS_ENV, MACHINE, lightsailRuleKey(OPEN_HTTPS));
    assert.deepEqual(
      mock.calls.map(call => call.operation),
      ["GetInstancePortStates", "CloseInstancePublicPorts"],
    );
    assert.deepEqual(mock.calls[1].body, {
      instanceName: "web",
      portInfo: {
        fromPort: 443,
        toPort: 443,
        protocol: "tcp",
        cidrs: ["203.0.113.0/24"],
      },
    });

    const before = mock.calls.length;
    await assert.rejects(
      deleteLightsailFirewallRule(FAKE_AWS_ENV, MACHINE, "missing-key"),
      error => error.statusCode === 409,
    );
    assert.equal(mock.calls.slice(before).some(call => call.operation === "CloseInstancePublicPorts"), false);
  } finally {
    mock.restore();
  }
});

test("updateLightsailFirewallRule：Put 完整替換並保留其他規則與別名", async () => {
  const aliasRule = {
    fromPort: 22,
    toPort: 22,
    protocol: "tcp",
    cidrs: [],
    ipv6Cidrs: [],
    cidrListAliases: ["lightsail-connect"],
    state: "open",
  };
  const mock = installLightsailMock(operation => {
    if (operation === "GetInstancePortStates") {
      return { body: { portStates: [aliasRule, OPEN_HTTPS] } };
    }
    return {};
  });

  try {
    const result = await updateLightsailFirewallRule(
      FAKE_AWS_ENV,
      MACHINE,
      lightsailRuleKey(aliasRule),
      {
        protocol: "tcp",
        fromPort: 2222,
        toPort: 2222,
        cidrs: ["198.51.100.10/32"],
      },
    );
    assert.deepEqual(
      mock.calls.map(call => call.operation),
      ["GetInstancePortStates", "PutInstancePublicPorts"],
    );
    assert.deepEqual(mock.calls[1].body, {
      instanceName: "web",
      portInfos: [
        {
          fromPort: 443,
          toPort: 443,
          protocol: "tcp",
          cidrs: ["203.0.113.0/24"],
        },
        {
          fromPort: 2222,
          toPort: 2222,
          protocol: "tcp",
          cidrs: ["198.51.100.10/32"],
          cidrListAliases: ["lightsail-connect"],
        },
      ],
    });
    assert.equal(result.key, lightsailRuleKey({
      protocol: "tcp",
      fromPort: 2222,
      toPort: 2222,
      cidrs: ["198.51.100.10/32"],
      ipv6Cidrs: [],
      cidrListAliases: ["lightsail-connect"],
    }));

    const before = mock.calls.length;
    await assert.rejects(
      updateLightsailFirewallRule(FAKE_AWS_ENV, MACHINE, "missing-key", {
        protocol: "tcp",
        fromPort: 80,
        toPort: 80,
        cidrs: ["0.0.0.0/0"],
      }),
      error => error.statusCode === 409,
    );
    assert.equal(mock.calls.slice(before).some(call => call.operation === "PutInstancePublicPorts"), false);
  } finally {
    mock.restore();
  }
});
