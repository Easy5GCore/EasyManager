import { useState } from "react";
import { ScrollText } from "lucide-react";
import { Page } from "@/components/layout/AppShell";
import { PageHeader, Segmented } from "@/components/ui";
import { LiveTab } from "@/components/logs/LiveTab";
import { SourcesTab } from "@/components/logs/SourcesTab";
import { ShippingTab } from "@/components/logs/ShippingTab";
import { SettingsTab } from "@/components/logs/SettingsTab";

type Tab = "live" | "sources" | "shipping" | "settings";

/** The Logs page: every node's logs in one place, live, with shipping out to syslog. */
export function LogsPage() {
  const [tab, setTab] = useState<Tab>("live");
  return (
    <Page>
      <PageHeader
        icon={<ScrollText className="size-4.5" />}
        title="Logs"
        description="The logs of every node in the cluster and of EasyManager itself, shipped here in real time. Search them, follow them live, and forward the merged stream to your own syslog servers."
      />
      <div className="mb-4 flex justify-center">
        <Segmented<Tab>
          value={tab}
          onChange={setTab}
          options={[
            { value: "live", label: "Live" },
            { value: "sources", label: "Sources" },
            { value: "shipping", label: "Shipping" },
            { value: "settings", label: "Settings" },
          ]}
        />
      </div>
      {tab === "live" && <LiveTab />}
      {tab === "sources" && <SourcesTab />}
      {tab === "shipping" && <ShippingTab />}
      {tab === "settings" && <SettingsTab />}
    </Page>
  );
}
