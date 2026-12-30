// The single console's page: a product's own page in a same-origin iframe at
// /p/<product>[-a|b]/<path>, its nav tree beside it (the shared side nav:
// width fits the longest name, resizable, collapsible), the address bar,
// highlighted item, back/forward and tab title kept in step by messages.
import { useEffect, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate, useRouterState } from "@tanstack/react-router";
import { ChevronRight, Waypoints } from "lucide-react";
import { toast } from "sonner";
import {
  CONSOLE_PRODUCTS,
  consoleTo,
  nodeOptions,
  nodeRoleOf,
  standbyText,
  itemFor,
  navigateMessage,
  pageTitle,
  parseProductMessage,
  productPathOf,
  proxySrc,
  type NavItem,
  type NavSection,
  type ProductKey,
} from "@/lib/console";
import { cn } from "@/lib/utils";
import { SideNav, SideNavLabel } from "@/components/layout/SidePanel";
import { Badge, Button, Callout, Card, CardHeader, Confirm, Empty, ErrorBox, Segmented, Spinner } from "@/components/ui";
import { api, errorMessage, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import type { StandbyProduct } from "@/lib/standby";
import { CLUSTER_CONTROL } from "@/lib/permissions";
import { clusterKey, followSwitchover } from "@/components/cluster/useCluster";
import { useProductNav } from "@/components/console/useConsole";
import { StandbyNode } from "@/components/console/StandbyNode";
import { ProductRawFiles } from "@/components/console/RawFiles";
import { RAW_FILES_PATH } from "@/lib/rawfiles";
import { MMTEL_PATH } from "@/lib/mmtel";
import { MMTelServer } from "@/components/console/MMTelServer";

/** The tree of one product: sections, items and one level of children. */
export function ProductTree({ product, sections, current }: { product: ProductKey; sections: NavSection[]; current: string }) {
  const active = itemFor(sections, current);
  const row = (i: NavItem, depth: number) =>
    i.path === "" ? (
      <li key={`g-${i.label}`}>
        <p className="px-2 pt-1.5 pb-0.5 text-[12px] font-semibold text-fg-muted" style={{ marginLeft: depth * 12 }}>
          {i.label}
        </p>
        {i.children && i.children.length > 0 && <ul className="mt-0.5 space-y-0.5">{i.children.map((c) => row(c, depth + 1))}</ul>}
      </li>
    ) : (
    <li key={i.path}>
      <Link
        to={i.to ?? consoleTo(product, i.path)}
        aria-current={active === i ? "page" : undefined}
        className={cn(
          "flex items-center gap-2 rounded-md border px-2 py-1.5 text-[13px]",
          active === i ? "border-accent/40 bg-accent-soft" : "border-transparent hover:bg-surface-3",
        )}
        style={{ marginLeft: depth * 12 }}
      >
        <SideNavLabel name={i.label} />
        {i.scope === "node" && (
          <span className="shrink-0 text-[10px] text-fg-subtle" title="Per node: pick Node A or Node B above the page">
            Node
          </span>
        )}
      </Link>
      {i.children && i.children.length > 0 && <ul className="mt-0.5 space-y-0.5">{i.children.map((c) => row(c, depth + 1))}</ul>}
    </li>
    );
  return (
    <ul className="space-y-0.5 p-1.5">
      {sections.map((s) => (
        <li key={s.id} className="pt-2 first:pt-0">
          <p className="label-caps px-2 pb-1">{s.title}</p>
          <ul className="space-y-0.5">{s.items.map((i) => row(i, 0))}</ul>
        </li>
      ))}
    </ul>
  );
}

/** StandbyCard stands in for a standby node's page: it serves none, so EasyManager says so and offers the two ways on. */
function StandbyCard({ product, letter, title }: { product: ProductKey; letter: "a" | "b"; title: string }) {
  const can = useCan();
  const qc = useQueryClient();
  const navigate = useNavigate();
  const [ask, setAsk] = useState(false);
  const sw = useMutation({
    mutationFn: () => unwrap(api.POST("/cluster/switchover", { body: { pair: product, node: letter } })),
    onSuccess: (r) => {
      setAsk(false);
      if (r.accepted) {
        followSwitchover();
        void qc.invalidateQueries({ queryKey: clusterKey });
        toast.success("Switchover started");
      } else toast.error(r.reason || "The pair refused the switchover");
    },
  });
  return (
    <div className="p-6" data-standby={letter}>
      <Card>
        <CardHeader title={<span className="flex items-center gap-2">{title}: Node {letter.toUpperCase()}<Badge tone="info">Role: Standby</Badge></span>} />
        <div className="space-y-4 px-4 py-4">
          <Callout tone="info">{standbyText(letter)}</Callout>
          <div className="flex flex-wrap gap-2">
            <Button variant="primary" onClick={() => void navigate({ to: consoleTo(product, "/ha") })}>
              High Availability
            </Button>
            {can(CLUSTER_CONTROL) && (
              <Button onClick={() => setAsk(true)}>Make Active</Button>
            )}
          </div>
        </div>
      </Card>
      {product !== "epdg" && (
        <div className="mt-4">
          <StandbyNode product={product as StandbyProduct} node={letter} />
        </div>
      )}
      <Confirm open={ask} onOpenChange={setAsk} title={`Make Node ${letter.toUpperCase()} Active?`} confirmLabel="Make Active" loading={sw.isPending} onConfirm={() => sw.mutate()}>
        The pair switches over through the packet core. The pair checks the target first and says why when it refuses.
        <ErrorBox error={sw.error ? errorMessage(sw.error) : undefined} className="mt-3" />
      </Confirm>
    </div>
  );
}

/** ConsolePage is /c/<product>/<path>. */
export function ConsolePage({ productOverride, pathOverride }: { productOverride?: ProductKey; pathOverride?: string } = {}) {
  const loc = useRouterState({ select: (s) => ({ pathname: s.location.pathname, search: s.location.searchStr }) });
  const navigate = useNavigate();
  const parsed = pathOverride ? { product: productOverride ?? "core", path: pathOverride, node: "" as const } : productPathOf(loc.pathname, loc.search);
  const product = (productOverride ?? parsed?.product ?? "core") as ProductKey;
  const meta = CONSOLE_PRODUCTS.find((p) => p.key === product);
  const path = parsed?.path ?? "/";
  const urlNode = parsed?.node ?? "";
  const nav = useProductNav(product, "");
  const item = itemFor(nav.sections, path);
  const pairs = nav.v?.pairs ?? [];
  const activeLetter = (pairs.find((p) => p.kind === product)?.active as "a" | "b" | "") || "a";
  const nodeScoped = item?.scope === "node";
  const node: "a" | "b" | "" = nodeScoped ? (urlNode || (activeLetter as "a" | "b")) : "";
  const standby = nodeScoped && nodeRoleOf(pairs, product, node) === "standby";
  const frame = useRef<HTMLIFrameElement>(null);
  const reported = useRef(path);
  const seg = `${product}${node ? `-${node}` : ""}`;
  // The iframe is made once per node and product; later navigation is by message.
  const [src, setSrc] = useState(() => proxySrc(product, node, path));
  const srcSeg = useRef(seg);
  useEffect(() => {
    if (srcSeg.current !== seg) {
      srcSeg.current = seg;
      reported.current = path;
      setSrc(proxySrc(product, node, path));
    }
  }, [seg, product, node, path]);

  // Product to parent.
  useEffect(() => {
    const on = (ev: MessageEvent) => {
      const m = parseProductMessage(ev, window.location.origin, frame.current?.contentWindow);
      if (!m) return;
      if (m.title || m.type === "route") document.title = pageTitle(meta?.title ?? product, m.title);
      if (m.type === "route" && m.path !== reported.current) {
        reported.current = m.path;
        const [p, q] = m.path.split("?");
        const search = new URLSearchParams(q ?? "");
        if (urlNode) search.set("node", urlNode);
        void navigate({ to: consoleTo(product, p) + (search.toString() ? `?${search}` : "") });
      }
      if (m.type === "auth") {
        toast.info("The product asked for a new sign-in; EasyManager is signing you in again");
        const f = frame.current;
        if (f) f.src = proxySrc(product, node, reported.current);
      }
    };
    window.addEventListener("message", on);
    return () => window.removeEventListener("message", on);
  }, [product, meta, node, urlNode, navigate]);
  // Parent to product: the address changed (sidebar, back, forward).
  useEffect(() => {
    if (path === reported.current) return;
    reported.current = path;
    frame.current?.contentWindow?.postMessage(navigateMessage(path), window.location.origin);
  }, [path]);
  useEffect(() => () => void (document.title = "EasyManager"), []);

  if (!meta) return <Empty title="Unknown Product" />;
  if (nav.v && !nav.owned) {
    return (
      <div className="p-6">
        <Card>
          <Empty icon={<Waypoints className="size-6" />} title={`EasyManager Does Not Own ${meta.title} Yet`}>
            {meta.key === "dns"
              ? "EasyDNS is opened through the packet core, so EasyManager needs the core's owner code first."
              : `Take ownership of ${meta.title} on Adopt and Own to open its pages here, as yourself, with your EasyManager role.`}
            <div className="mt-4">
              <Link to="/adopt">
                <Button variant="primary">Adopt and Own</Button>
              </Link>
            </div>
          </Empty>
        </Card>
      </div>
    );
  }
  const setNode = (n: "a" | "b") => {
    const q = new URLSearchParams(path.split("?")[1] ?? "");
    q.set("node", n);
    void navigate({ to: consoleTo(product, path.split("?")[0]) + `?${q}` });
  };
  return (
    <div className="flex h-[calc(100vh-3.5rem)] min-h-0">
      <SideNav id={`console.${product}`} title={meta.title} count={nav.sections.reduce((n, s) => n + s.items.length, 0)} label={`${meta.title} pages`} className="border-r border-line bg-surface-2/40">
        {nav.loading ? <Spinner className="m-4" /> : nav.error ? <Callout tone="warn" className="m-2">{nav.error.message}</Callout> : <ProductTree product={product} sections={nav.sections} current={path} />}
      </SideNav>
      <div className="flex min-w-0 flex-1 flex-col">
        <div className="flex h-10 shrink-0 items-center gap-2 border-b border-line bg-surface px-4 text-[13px]">
          <span className="font-medium">{meta.title}</span>
          {item && (
            <>
              <ChevronRight className="size-3.5 text-fg-subtle" aria-hidden />
              <span className="text-fg-muted">{item.label}</span>
            </>
          )}
          <span className="flex-1" />
          {nodeScoped ? (
            <Segmented
              value={(node || "a") as "a" | "b"}
              onChange={setNode}
              options={nodeOptions(pairs, product)}
            />
          ) : (
            item && <Badge tone="info">Pair: Active Node</Badge>
          )}
        </div>
        {product === "ims" && path.split("?")[0] === MMTEL_PATH ? <div className="min-h-0 flex-1 overflow-auto"><MMTelServer /></div> : path.split("?")[0] === RAW_FILES_PATH ? <ProductRawFiles product={product as StandbyProduct} node={(node || "a") as "a" | "b"} /> : standby ? <StandbyCard product={product} letter={node as "a" | "b"} title={meta.title} /> : <iframe ref={frame} key={seg} title={`${meta.title} ${item?.label ?? ""}`.trim()} src={src} className="min-h-0 w-full flex-1 border-0 bg-surface" />}
      </div>
    </div>
  );
}
