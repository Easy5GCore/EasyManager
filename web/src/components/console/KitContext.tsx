// KitContext names the kit product the shared kit pages (site settings, services, logs, backups, managed files, log
// files) talk to: the ePDG (the default) or the Wi-Fi gateway (EasyAGW). Both kits serve the same management API.
import { createContext, useContext } from "react";
import type { KitProduct } from "@/lib/epdg";

export const KitContext = createContext<KitProduct>("epdg");

/** useKit is the kit product of the page. */
export function useKit(): KitProduct {
  return useContext(KitContext);
}
