// Building blocks of the Overview and Health pages: dense cards with an
// upper-case label, a big value, a muted subline and an icon tile; split
// cards whose cells are divided by 1 px borders (a grid whose gap shows the
// line colour); and a usage meter.
import { Link } from "@tanstack/react-router";
import { cn } from "@/lib/utils";
import { Tip } from "@/components/ui";

export type Tone = "neutral" | "ok" | "warn" | "err" | "info";

const tileTone: Record<Tone, string> = {
  neutral: "bg-surface-3 text-fg-muted",
  ok: "bg-ok-soft text-ok",
  warn: "bg-warn-soft text-warn",
  err: "bg-err-soft text-err",
  info: "bg-accent-soft text-accent",
};

const valueTone: Record<Tone, string> = {
  neutral: "",
  ok: "",
  warn: "text-warn",
  err: "text-err",
  info: "",
};

export const drill = "text-[12px] text-accent hover:underline";

/** IconTile is the small rounded square at a card's top right. */
export function IconTile({
  icon,
  tone = "neutral",
}: {
  icon: React.ReactNode;
  tone?: Tone;
}) {
  return (
    <span
      className={cn(
        "grid size-8 shrink-0 place-items-center rounded-md [&>svg]:size-4",
        tileTone[tone],
      )}
      aria-hidden
    >
      {icon}
    </span>
  );
}

/** N is a number inside a subline, in the text colour (or a tone). */
export function N({
  children,
  tone,
}: {
  children: React.ReactNode;
  tone?: "ok" | "warn" | "err";
}) {
  return (
    <span
      className={cn(
        "font-medium tabular-nums",
        tone === "ok" && "text-ok",
        tone === "warn" && "text-warn",
        tone === "err" && "text-err",
        !tone && "text-fg",
      )}
    >
      {children}
    </span>
  );
}

/** Cell is one figure of a card: label, value, subline, icon tile. It has a
 * fixed minimum height so the cells of neighbouring cards line up. */
export function Cell({
  label,
  value,
  sub,
  tip,
  tone = "neutral",
  icon,
  muted,
  to,
  dense,
  className,
}: {
  label: string;
  value: React.ReactNode;
  sub?: React.ReactNode;
  /** What exactly the number counts. */
  tip: React.ReactNode;
  tone?: Tone;
  icon?: React.ReactNode;
  /** The figure isn't available: shown dimmed. */
  muted?: boolean;
  to?: React.ReactNode;
  /** Less padding, a smaller value and no empty subline: for cards that
   * hold many figures in a fixed height (the Health page's function cards). */
  dense?: boolean;
  className?: string;
}) {
  return (
    <div
      className={cn(
        "flex min-w-0 flex-col bg-surface px-4",
        dense ? "py-2.5" : "py-3",
        className,
      )}
    >
      <Tip content={tip}>
        <div className="flex min-w-0 cursor-default items-start gap-2">
          <div className="min-w-0 flex-1">
            <p className="label-caps truncate">{label}</p>
            <p
              className={cn(
                "font-semibold tracking-tight tabular-nums",
                dense
                  ? "mt-0.5 text-[19px] leading-6"
                  : "mt-1 text-[22px] leading-7",
                muted ? "text-fg-subtle" : valueTone[tone],
              )}
            >
              {value}
            </p>
          </div>
          {icon && <IconTile icon={icon} tone={muted ? "neutral" : tone} />}
        </div>
      </Tip>
      {(!dense || sub) && (
        <div className="mt-0.5 min-h-4 truncate text-[12px] text-fg-muted">
          {sub}
        </div>
      )}
      {to && <div className="mt-1">{to}</div>}
    </div>
  );
}

/** Split is a grid of cells divided by 1 px lines. */
export function Split({
  className,
  children,
}: {
  className?: string;
  children: React.ReactNode;
}) {
  return <div className={cn("grid gap-px bg-line", className)}>{children}</div>;
}

/** SplitCard is a card whose body is a Split, under an optional header. */
export function SplitCard({
  icon,
  title,
  badge,
  link,
  className,
  children,
}: {
  icon?: React.ReactNode;
  title: string;
  badge?: React.ReactNode;
  link?: React.ReactNode;
  className?: string;
  children: React.ReactNode;
}) {
  return (
    <div
      className={cn("panel flex min-w-0 flex-col overflow-hidden", className)}
    >
      <div className="flex items-center gap-2 bg-surface px-4 py-2.5">
        {icon && <span className="text-fg-subtle [&>svg]:size-4">{icon}</span>}
        <h2 className="label-caps whitespace-nowrap">{title}</h2>
        {badge}
        <span className="ml-auto shrink-0">{link}</span>
      </div>
      <div className="flex-1 border-t border-line">{children}</div>
    </div>
  );
}

/** KpiCard is a single-figure card of the top row. */
export function KpiCard({
  label,
  value,
  sub,
  tip,
  icon,
  tone = "neutral",
  to,
  params,
  search,
}: {
  label: string;
  value: React.ReactNode;
  sub: React.ReactNode;
  tip: React.ReactNode;
  icon: React.ReactNode;
  tone?: Tone;
  to?: string;
  params?: Record<string, string>;
  search?: Record<string, string>;
}) {
  const body = (
    <Tip content={tip}>
      <div
        className={cn(
          "panel flex h-full min-w-0 items-start gap-3 px-4 py-3.5",
          to && "transition-colors hover:border-line-strong",
        )}
      >
        <div className="min-w-0 flex-1">
          <p className="label-caps truncate">{label}</p>
          <p
            className={cn(
              "mt-1.5 text-[26px] leading-8 font-semibold tracking-tight tabular-nums",
              valueTone[tone],
            )}
          >
            {value}
          </p>
          <p className="mt-0.5 text-[12px] leading-snug text-fg-muted">{sub}</p>
        </div>
        <IconTile icon={icon} tone={tone} />
      </div>
    </Tip>
  );
  if (!to) return body;
  return (
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    <Link
      to={to as any}
      params={params as any}
      search={search as any}
      className="block min-w-0"
    >
      {body}
    </Link>
  );
}

/** Meter is a thin usage bar: accent, warning above 75 %, error above 90 %. */
export function Meter({ value, max }: { value: number; max: number }) {
  const pct = max > 0 ? Math.min(100, (value / max) * 100) : 0;
  const tone = pct > 90 ? "bg-err" : pct > 75 ? "bg-warn" : "bg-accent";
  return (
    <div className="h-1.5 w-full overflow-hidden rounded-full bg-surface-3">
      <div className={`h-full ${tone}`} style={{ width: `${pct}%` }} />
    </div>
  );
}
