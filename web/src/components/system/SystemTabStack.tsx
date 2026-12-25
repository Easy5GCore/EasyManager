// SystemTabStack is the layout of every tab of the System page: its cards
// stack in one full-width column, never side by side (owner rule,
// 2026-12-20). Grids inside a card are fine; the cards themselves always go
// through this wrapper, so a new tab follows the rule too.
import type { ReactNode } from "react";

export function SystemTabStack({ children }: { children: ReactNode }) {
  return <div className="space-y-5">{children}</div>;
}
