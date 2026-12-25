import { useState } from "react";
import { ChevronRight, KeyRound } from "lucide-react";
import { cn } from "@/lib/utils";
import type { TreeNode } from "@/lib/apidocs/schema";

function fmt(v: unknown): string {
  return typeof v === "string" ? v : JSON.stringify(v);
}

function Chip({ children, tone = "neutral", title }: { children: React.ReactNode; tone?: "neutral" | "warn" | "info" | "err" | "accent"; title?: string }) {
  const tones = {
    neutral: "bg-neutral-soft text-fg-muted",
    warn: "bg-warn-soft text-warn",
    info: "bg-info-soft text-info",
    err: "bg-err-soft text-err",
    accent: "bg-accent-soft text-accent",
  };
  return (
    <span title={title} className={cn("inline-flex items-center gap-1 rounded px-1.5 py-px text-[10.5px] font-medium whitespace-nowrap", tones[tone])}>
      {children}
    </span>
  );
}

/** FieldList renders a node's fields (or the node itself for a scalar body). */
type Mode = "request" | "response";

/** SchemaTree shows a body's fields; in responses "required" means "always present". */
export function SchemaTree({ root, emptyText = "No fields.", mode = "request" }: { root: TreeNode; emptyText?: string; mode?: Mode }) {
  if (!root.children.length && !root.variants) {
    if (root.type === "object" || !root.type) return <p className="text-sm text-fg-muted">{emptyText}</p>;
    return (
      <ul className="divide-y divide-line rounded-md border border-line">
        <Field node={{ ...root, name: root.name || "(body)" }} depth={0} mode={mode} />
      </ul>
    );
  }
  return (
    <div className="space-y-2">
      {root.type.startsWith("array") && <p className="text-xs text-fg-muted">A JSON array; each item:</p>}
      {root.variants && !root.children.length ? (
        <Variants node={root} depth={0} mode={mode} />
      ) : (
        <ul className="divide-y divide-line rounded-md border border-line">
          {root.children.map((c) => (
            <Field key={c.name} node={c} depth={0} mode={mode} />
          ))}
        </ul>
      )}
    </div>
  );
}

function Variants({ node, depth, mode }: { node: TreeNode; depth: number; mode: Mode }) {
  const [i, setI] = useState(0);
  const v = node.variants![i];
  return (
    <div className="space-y-1.5">
      <div className="flex flex-wrap items-center gap-1 text-xs text-fg-muted">
        One of:
        {node.variants!.map((x, k) => (
          <button
            key={k}
            type="button"
            onClick={() => setI(k)}
            className={cn("rounded px-1.5 py-0.5 font-medium", k === i ? "bg-accent-soft text-accent" : "hover:bg-surface-3")}
          >
            {x.label}
          </button>
        ))}
      </div>
      {v.node.children.length ? (
        <ul className="divide-y divide-line rounded-md border border-line">
          {v.node.children.map((c) => (
            <Field key={c.name} node={c} depth={depth + 1} mode={mode} />
          ))}
        </ul>
      ) : (
        <p className="text-xs text-fg-muted">{v.node.description ?? v.node.type}</p>
      )}
    </div>
  );
}

function Field({ node, depth, mode }: { node: TreeNode; depth: number; mode: Mode }) {
  const nested = node.children.length > 0 || !!node.variants;
  const [open, setOpen] = useState(depth === 0 && node.children.length > 0 && node.children.length <= 6);
  return (
    <li className="px-3 py-2">
      <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
        {nested ? (
          <button
            type="button"
            onClick={() => setOpen(!open)}
            aria-expanded={open}
            className="inline-flex items-baseline gap-1 text-left"
          >
            <ChevronRight className={cn("size-3.5 shrink-0 self-center text-fg-subtle transition-transform", open && "rotate-90")} aria-hidden />
            <code className="mono text-[13px] font-semibold text-fg">{node.name}</code>
          </button>
        ) : (
          <code className="mono text-[13px] font-semibold text-fg">{node.name}</code>
        )}
        <span className="mono text-xs text-fg-muted">{node.type}</span>
        {mode === "response" ? (
          !node.required && <span className="text-[11px] text-fg-subtle">may be absent</span>
        ) : node.required ? (
          <Chip tone="err">required</Chip>
        ) : (
          <span className="text-[11px] text-fg-subtle">optional</span>
        )}
        {node.nullable && <Chip>nullable</Chip>}
        {node.readOnly && <Chip tone="info" title="Returned by the server; ignored in requests">read-only</Chip>}
        {node.writeOnly && <Chip tone="warn" title="Accepted on write, never returned">write-only</Chip>}
        {node.secret && (
          <Chip tone="warn" title="A secret: never returned in responses, masked in the console">
            <KeyRound className="size-3" aria-hidden />
            secret
          </Chip>
        )}
        {node.deprecated && <Chip tone="err">deprecated</Chip>}
      </div>
      {(node.description || node.enum || node.hasDefault || node.constraints.length > 0 || node.examples) && (
        <div className={cn("mt-1 space-y-1 text-[13px] text-fg-muted", nested && "pl-4.5")}>
          {node.description && <p className="whitespace-pre-line">{node.description}</p>}
          <div className="flex flex-wrap items-center gap-1.5 text-xs">
            {node.enum && (
              <span className="flex flex-wrap items-center gap-1">
                <span className="text-fg-subtle">One of</span>
                {node.enum.map((e) => (
                  <code key={fmt(e)} className="mono rounded bg-surface-2 px-1 text-fg">
                    {fmt(e) === "" ? '""' : fmt(e)}
                  </code>
                ))}
              </span>
            )}
            {node.hasDefault && (
              <span>
                <span className="text-fg-subtle">Default</span> <code className="mono rounded bg-surface-2 px-1 text-fg">{fmt(node.default)}</code>
              </span>
            )}
            {node.constraints.map((c) => (
              <code key={c} className="mono rounded bg-surface-2 px-1">
                {c}
              </code>
            ))}
            {node.examples && !node.secret && node.examples.length > 0 && (
              <span>
                <span className="text-fg-subtle">Example</span> <code className="mono rounded bg-surface-2 px-1 text-fg">{fmt(node.examples[0])}</code>
              </span>
            )}
          </div>
        </div>
      )}
      {nested && open && (
        <div className="mt-2 ml-1.5 border-l border-line pl-3">
          {node.variants && !node.children.length ? (
            <Variants node={node} depth={depth} mode={mode} />
          ) : (
            <ul className="divide-y divide-line">
              {node.children.map((c) => (
                <Field key={c.name} node={c} depth={depth + 1} mode={mode} />
              ))}
            </ul>
          )}
        </div>
      )}
    </li>
  );
}
