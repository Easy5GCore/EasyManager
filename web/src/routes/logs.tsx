import { ScrollText } from "lucide-react";
import { Page } from "@/components/layout/AppShell";
import { PageHeader } from "@/components/ui";
import { SectionLayout } from "@/components/layout/SectionLayout";
import { useSection } from "@/components/layout/useSection";
import type { SectionItem } from "@/lib/sectionnav";
import { LiveTab } from "@/components/logs/LiveTab";
import { SourcesTab } from "@/components/logs/SourcesTab";
import { ShippingTab } from "@/components/logs/ShippingTab";
import { SettingsTab } from "@/components/logs/SettingsTab";

type Tab = "live" | "sources" | "shipping" | "settings";

const SECTIONS: SectionItem<Tab>[] = [
  { id: "live", label: "Live" },
  { id: "sources", label: "Sources" },
  { id: "shipping", label: "Shipping" },
  { id: "settings", label: "Settings" },
];

/** The Logs page: every node's logs in one place, live, with shipping out to syslog. */
export function LogsPage() {
  const [tab, setTab] = useSection("/logs", SECTIONS, "live");
  return (
    <SectionLayout id="logs" title="Logs" sections={SECTIONS} current={tab} onSelect={setTab}>
    <Page>
      <PageHeader
        icon={<ScrollText className="size-4.5" />}
        title="Logs"
        description="The logs of every node in the cluster and of EasyManager itself, shipped here in real time. Search them, follow them live, and forward the merged stream to your own syslog servers."
      />
      {tab === "live" && <LiveTab />}
      {tab === "sources" && <SourcesTab />}
      {tab === "shipping" && <ShippingTab />}
      {tab === "settings" && <SettingsTab />}
    </Page>
    </SectionLayout>
  );
}
