import assert from "node:assert/strict";
import test from "node:test";
import { derive, formatKycStatus } from "./tester.ts";

test("formatKycStatus treats portal not_flagged and unflagged states as 无", () => {
  assert.equal(
    formatKycStatus({ kyc: { status: "not_required" }, portalKyc: { state: "not_flagged" } }),
    "无",
  );
  assert.equal(
    formatKycStatus({ kyc: { status: "not_required" }, portalKyc: { state: "unflagged" } }),
    "无",
  );
  assert.equal(
    formatKycStatus({ kyc: { status: "not_required" }, portalKyc: { state: "unknown", reason: "too_large" } }),
    "无",
  );
});

test("formatKycStatus detects subscription and portal KYC requirements accurately", () => {
  assert.equal(
    formatKycStatus({ kyc: { status: "not_required" }, portalKyc: { state: "flagged" } }),
    "门户 KYC",
  );
  assert.equal(
    formatKycStatus({
      kyc: { status: "not_required" },
      portalKyc: { state: "not_flagged", verificationUrl: "https://claude.ai/verify" },
    }),
    "门户 KYC",
  );
  assert.equal(
    formatKycStatus({ kyc: { status: "required" }, portalKyc: { state: "not_flagged" } }),
    "订阅 KYC",
  );
  assert.equal(
    formatKycStatus({ kyc: { status: "required" }, portalKyc: { state: "flagged" } }),
    "订阅 KYC / 门户 KYC",
  );
});

test("derive normalizes legacy kyc_required and plan_tier fields", () => {
  const rec = { plan_tier: "default_claude_ai", kyc_required: false, claude_session_key: "sk-ant-test" };
  derive(rec);
  assert.equal(rec.plan_tier, "Free");
  assert.equal(rec.kyc_status, "无");
  assert.equal(rec.claude_registered, true);
});
