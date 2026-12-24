import assert from "node:assert/strict";
import test from "node:test";

import { normalizeOciShareTargets } from "../src/server/utils/share-oci.js";

const VALID_TARGET = {
  accountId: 1,
  region: "eu-frankfurt-1",
  instanceId: "ocid1.instance.oc1.eu-frankfurt-1.aaaaexample",
  displayName: "runner",
};

test("normalizeOciShareTargets：省略或空值回傳空清單", () => {
  assert.deepEqual(normalizeOciShareTargets(undefined), { valid: true, targets: [] });
  assert.deepEqual(normalizeOciShareTargets(null), { valid: true, targets: [] });
  assert.deepEqual(normalizeOciShareTargets([]), { valid: true, targets: [] });
});

test("normalizeOciShareTargets：正規化、去重並接受 ociAccountId 別名", () => {
  const result = normalizeOciShareTargets([
    VALID_TARGET,
    { ...VALID_TARGET, displayName: "重複" },
    { ociAccountId: "2", region: "us-ashburn-1", instanceId: "ocid1.instance.oc1.iad.example" },
  ]);
  assert.equal(result.valid, true);
  assert.deepEqual(result.targets, [
    VALID_TARGET,
    {
      accountId: 2,
      region: "us-ashburn-1",
      instanceId: "ocid1.instance.oc1.iad.example",
      displayName: "",
    },
  ]);
});

test("normalizeOciShareTargets：拒絕格式錯誤的目標", () => {
  const invalidCases = [
    "not-an-array",
    [null],
    [{ ...VALID_TARGET, accountId: 0 }],
    [{ ...VALID_TARGET, accountId: "abc" }],
    [{ ...VALID_TARGET, region: "bad region" }],
    [{ ...VALID_TARGET, instanceId: "ocid1.volume.oc1.example" }],
    [{ ...VALID_TARGET, displayName: "x".repeat(201) }],
  ];
  for (const raw of invalidCases) {
    const result = normalizeOciShareTargets(raw);
    assert.equal(result.valid, false);
    assert.equal(typeof result.error, "string");
  }
});

test("normalizeOciShareTargets：超過 50 台上限被拒", () => {
  const targets = Array.from({ length: 51 }, (_, index) => ({
    accountId: 1,
    region: "eu-frankfurt-1",
    instanceId: `ocid1.instance.oc1.eu-frankfurt-1.instance${index}`,
  }));
  const result = normalizeOciShareTargets(targets);
  assert.equal(result.valid, false);
  assert.match(result.error, /最多/);
});
