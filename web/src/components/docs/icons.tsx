import {
  Activity,
  BookOpen,
  Cable,
  Compass,
  Database,
  FileCog,
  Gauge,
  Globe,
  HeartPulse,
  KeyRound,
  Layers,
  LifeBuoy,
  LineChart,
  Network,
  Phone,
  PhoneCall,
  PhoneOutgoing,
  Radio,
  RadioTower,
  Rocket,
  Router,
  ScrollText,
  Server,
  Settings2,
  Shield,
  ShieldCheck,
  Users,
  Waypoints,
  Workflow,
  Wrench,
  type LucideIcon,
} from "lucide-react";
import type { DocIconName } from "@/lib/docs/icon-names";

const icons: Record<DocIconName, LucideIcon> = {
  Activity,
  BookOpen,
  Cable,
  Compass,
  Database,
  FileCog,
  Gauge,
  Globe,
  HeartPulse,
  KeyRound,
  Layers,
  LifeBuoy,
  LineChart,
  Network,
  Phone,
  PhoneCall,
  PhoneOutgoing,
  Radio,
  RadioTower,
  Rocket,
  Router,
  ScrollText,
  Server,
  Settings2,
  Shield,
  ShieldCheck,
  Users,
  Waypoints,
  Workflow,
  Wrench,
};

/** A section's icon by its lucide-react name; a book when unknown. */
export function SectionIcon({
  name,
  className,
}: {
  name?: string;
  className?: string;
}) {
  const Icon = (name && icons[name as DocIconName]) || BookOpen;
  return <Icon className={className} aria-hidden />;
}
