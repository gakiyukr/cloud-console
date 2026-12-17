import assert from "node:assert/strict";
import test from "node:test";

import { buildOpenAllPortInfos, openLightsailFirewall } from "../src/server/utils/lightsail-firewall.js";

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

test("buildOpenAllPortInfos：IPv4 全開；啟用 IPv6 時同時加入 ::/0", () => {
  assert.deepEqual(buildOpenAllPortInfos(false), [
    {
      fromPort: 0,
      toPort: 65535,
      protocol: "all",
      cidrs: ["0.0.0.0/0"],
    },
  ]);
  assert.deepEqual(buildOpenAllPortInfos(true), [
    {
      fromPort: 0,
      toPort: 65535,
      protocol: "all",
      cidrs: ["0.0.0.0/0"],
      ipv6Cidrs: ["::/0"],
    },
  ]);
});

test("openLightsailFirewall：dualstack 執行個體同時全開 IPv4 與 IPv6", async () => {
  const mock = installLightsailMock(operation => {
    if (operation === "GetInstance") {
      return {
        body: {
          instance: {
            name: "web",
            ipAddressType: "dualstack",
            ipv6Addresses: ["2600:1f18:1234::5678"],
          },
        },
      };
    }
    return {};
  });

  try {
    const result = await openLightsailFirewall(FAKE_AWS_ENV, MACHINE);
    assert.equal(result.ipv6Opened, true);
    assert.deepEqual(
      mock.calls.map(call => call.operation),
      ["GetInstance", "PutInstancePublicPorts"],
    );
    assert.deepEqual(mock.calls[1].body, {
      instanceName: "web",
      portInfos: [
        {
          fromPort: 0,
          toPort: 65535,
          protocol: "all",
          cidrs: ["0.0.0.0/0"],
          ipv6Cidrs: ["::/0"],
        },
      ],
    });
  } finally {
    mock.restore();
  }
});

test("openLightsailFirewall：純 IPv4 執行個體不送 ipv6Cidrs", async () => {
  const mock = installLightsailMock(operation => {
    if (operation === "GetInstance") {
      return { body: { instance: { name: "web", ipAddressType: "ipv4", ipv6Addresses: [] } } };
    }
    return {};
  });

  try {
    const result = await openLightsailFirewall(FAKE_AWS_ENV, MACHINE);
    assert.equal(result.ipv6Opened, false);
    const putCall = mock.calls.find(call => call.operation === "PutInstancePublicPorts");
    assert.equal(putCall?.body.instanceName, "web");
    assert.deepEqual(putCall?.body.portInfos, [
      {
        fromPort: 0,
        toPort: 65535,
        protocol: "all",
        cidrs: ["0.0.0.0/0"],
      },
    ]);
    assert.equal("ipv6Cidrs" in (putCall?.body.portInfos?.[0] ?? {}), false);
  } finally {
    mock.restore();
  }
});

test("openLightsailFirewall：找不到執行個體時回 404 錯誤", async () => {
  const mock = installLightsailMock(() => ({ body: {} }));

  try {
    await assert.rejects(
      openLightsailFirewall(FAKE_AWS_ENV, MACHINE),
      error => error.statusCode === 404 && /找不到 Lightsail 執行個體/.test(error.message),
    );
  } finally {
    mock.restore();
  }
});
