// The Wi-Fi gateway System pages' pure helpers (tested in agwsystem.test.ts).

const commitRe = /^[0-9a-f]{40}$/;

/** isCommit says whether s is a full 40-hex commit id. */
export function isCommit(s: string): boolean {
  return commitRe.test(s.trim());
}

/** upgradeProblem says what is wrong with the upgrade form, or "" when it can be sent. */
export function upgradeProblem(ref: string, commit: string): string {
  if (ref.length > 200) return "Git Ref is at most 200 characters.";
  if (!isCommit(commit)) return "Expected Commit is the full 40-character commit id (lowercase hex).";
  return "";
}

/** upgradeOrder is the order of an upgrade in words (a single node is upgraded in place). */
export function upgradeOrder(single: boolean): string[] {
  if (single) return ["The node fetches the ref and installs it only when it resolves to the expected commit", "The daemon restarts (Wi-Fi access stops meanwhile)", "A final check that STa is open"];
  return [
    "The standby node fetches the ref and installs it",
    "Make Active moves the service to the upgraded node (phones re-authenticate)",
    "The other node is upgraded",
    "A final check that STa is open",
  ];
}

/** shortCommit shortens a commit id for display. */
export function shortCommit(c: string | null | undefined): string {
  return c ? c.slice(0, 10) : "—";
}

/** twagProblem says what the core page must tell the owner, or "" when the core is ready. */
export function twagProblem(t: { adopted: boolean; enabled: boolean; missing: string[]; wifi_dnn: boolean; error?: string }): string {
  if (!t.adopted) return "EasyManager does not own the packet core yet.";
  if (t.error) return t.error;
  if (!t.enabled) return "The core's TWAG side is off.";
  if (t.missing.length) return `The core does not accept ${t.missing.join(", ")}.`;
  if (!t.wifi_dnn) return "The core's plan has no Wi-Fi data network.";
  return "";
}
