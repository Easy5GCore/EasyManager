// What the Adopt and Own page and the Cluster page say about ownership:
// the chip of each pair, the next step, and the Open button's wording. Pure
// (tested in ownership.test.ts).
import type { FleetViewLike, OwnershipLike } from "./fleet.ts";

export type OwnTone = "ok" | "warn" | "err" | "info" | "neutral";

/** The products EasyManager claims itself, with the words the page uses for each. */
export const OWNABLE = [
  { kind: "core", name: "The Packet Core", short: "Core", codePrefix: "eo5gs-owner1:", where: "the core's Administration > Owner page", covers: "the core pair" },
  { kind: "ims", name: "EasyIMS", short: "EasyIMS", codePrefix: "eims-owner1:", where: "EasyIMS's Administration > Owner page", covers: "the IMS pair" },
  { kind: "epdg", name: "The ePDG", short: "ePDG", codePrefix: "eepdg-owner1:", where: "the ePDG node (run easycore-epdg-api owner-code as root)", covers: "one node of the ePDG pair; claim each node with its own code" },
  { kind: "dns", name: "EasyDNS", short: "EasyDNS", codePrefix: "edns-owner1:", where: "EasyDNS's Integrations > Owner page", covers: "the EasyDNS pair" },
  { kind: "agw", name: "The Wi-Fi Gateway", short: "Wi-Fi Gateway", codePrefix: "eagw-owner1:", where: "the gateway node (run easyagw-api owner-code as root)", covers: "one node of the Wi-Fi gateway pair; claim each node with its own code" },
] as const;

/** ownershipOf is a pair's ownership entry (undefined: an older server, or no cluster). */
export function ownershipOf(v: FleetViewLike | null | undefined, kind: string): OwnershipLike | undefined {
  return (v?.ownership ?? []).find((o) => o.product === kind);
}

/** ownerChip is the chip of a pair: "Owned" green, "Not Owned" grey, through the core blue, "Not Set Up" grey. A record the product did not accept is a warning. */
export function ownerChip(o: OwnershipLike | undefined): { text: string; tone: OwnTone; why: string } {
  if (!o) return { text: "Ownership: Not Known", tone: "neutral", why: "The server does not report ownership." };
  switch (o.state) {
    case "owned":
      if (!o.record_ok)
        return { text: "Ownership: Owned, Record Pending", tone: "warn", why: o.record_error || "The product has not accepted EasyManager's owner record yet; EasyManager sends it again at every poll." };
      return { text: "Ownership: Owned", tone: "ok", why: "EasyManager holds the owner token: it configures and opens this product." };
    case "partly_owned":
      return { text: "Ownership: Partly Owned", tone: "warn", why: "EasyManager owns one ePDG node. Claim the other node too, so EasyManager configures the whole pair." };
    case "through_core":
      return { text: `Ownership: ${o.label}`, tone: "info", why: o.product === "dns" ? "The core still owns EasyDNS: take it over under Adopt and Own, so EasyManager owns it itself (the core then keeps only the DNS plan)." : "EasyManager has not claimed the ePDG: Make Active goes through the core (the switchover key). Claim both nodes on Adopt and Own to manage the ePDG here." };
    case "absent":
      return { text: "Ownership: Not Set Up", tone: "neutral", why: "This pair is not part of the cluster." };
    default:
      return { text: "Ownership: Not Owned", tone: "neutral", why: "Adopted read-only: EasyManager cannot configure this product until you take ownership." };
  }
}

/** codeLooksRight checks a pasted owner code's prefix before it is sent ("" when it fits the product). */
export function codeProblem(kind: string, code: string): string {
  const p = OWNABLE.find((x) => x.kind === kind);
  const c = code.replace(/\s+/g, "");
  if (!p || c === "") return "";
  if (!c.startsWith(p.codePrefix)) return `An owner code of ${p.short === "Core" ? "the core" : p.short} starts with ${p.codePrefix}`;
  return "";
}

/** openWords is the Open button's tooltip: one-time sign-in when owned, the plain address otherwise. */
export function openWords(o: OwnershipLike | undefined): string {
  return o?.state === "owned" ? "Open signs you in as yourself, once (a one-time link), with your EasyManager role." : "EasyManager does not own this product: Open goes to its own sign-in page.";
}
