import { useState, type ReactNode } from "react";
import Markdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import type { Element, ElementContent } from "hast";
import { useRouter } from "@tanstack/react-router";
import { toast } from "sonner";
import {
  AlertTriangle,
  Check,
  Copy,
  Flame,
  Info,
  Lightbulb,
  Link2,
  Maximize2,
  MessageSquareWarning,
} from "lucide-react";
import { Dialog } from "@/components/ui";
import { cn } from "@/lib/utils";
import { highlight } from "@/lib/docs/highlight";
import { imageName } from "@/lib/docs/model";
import { images } from "./content";
import { remarkCallouts, remarkHeadingIds, type CalloutKind } from "./remark";

const remarkPlugins = [remarkGfm, remarkHeadingIds, remarkCallouts];

/** Renders a documentation page body. `path` is the page's own route. */
export function DocMarkdown({ body, path }: { body: string; path: string }) {
  const router = useRouter();
  const components: Components = {
    h2: (p) => <Heading level={2} path={path} {...p} />,
    h3: (p) => <Heading level={3} path={path} {...p} />,
    h4: (p) => <Heading level={4} path={path} {...p} />,
    a: ({ href = "", children, node: _n, ...rest }) => {
      void _n;
      if (href.startsWith("#")) {
        return (
          <a
            href={href}
            onClick={(e) => {
              e.preventDefault();
              scrollToId(decodeURIComponent(href.slice(1)));
              history.replaceState(history.state, "", href);
            }}
            {...rest}
          >
            {children}
          </a>
        );
      }
      if (href.startsWith("/")) {
        return (
          <a
            href={href}
            onClick={(e) => {
              if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
              e.preventDefault();
              router.navigate({ href });
            }}
            {...rest}
          >
            {children}
          </a>
        );
      }
      return (
        <a href={href} target="_blank" rel="noreferrer" {...rest}>
          {children}
        </a>
      );
    },
    p: ({ node, children, ...rest }) =>
      node && onlyImage(node) ? <>{children}</> : <p {...rest}>{children}</p>,
    img: ({ src, alt, title }) => (
      <Figure src={typeof src === "string" ? src : ""} alt={alt ?? ""} caption={title} />
    ),
    pre: ({ node }) => <CodeBlock node={node} />,
    code: ({ children, className }) => <code className={className}>{children}</code>,
    table: ({ children }) => (
      <div className="docs-table">
        <table>{children}</table>
      </div>
    ),
    aside: ({ className, children }) => (
      <Callout kind={calloutKind(className)}>{children}</Callout>
    ),
  };
  return (
    <div className="docs-prose">
      {/* skipHtml: raw HTML (the writers' verify comments) is never shown. */}
      <Markdown remarkPlugins={remarkPlugins} components={components} skipHtml>
        {body}
      </Markdown>
    </div>
  );
}

export function scrollToId(id: string) {
  const el = document.getElementById(id);
  if (el) el.scrollIntoView({ behavior: "smooth", block: "start" });
}

function onlyImage(node: Element) {
  const kids = node.children.filter(
    (c) => !(c.type === "text" && !c.value.trim()),
  );
  return kids.length === 1 && kids[0].type === "element" && kids[0].tagName === "img";
}

function text(nodes: ElementContent[]): string {
  return nodes
    .map((n) => (n.type === "text" ? n.value : n.type === "element" ? text(n.children) : ""))
    .join("");
}

/* ---------- Headings ---------- */

function Heading({
  level,
  path,
  id,
  children,
}: {
  level: 2 | 3 | 4;
  path: string;
  id?: string;
  children?: ReactNode;
  node?: Element;
}) {
  const Tag = `h${level}` as const;
  const copy = () => {
    if (!id) return;
    const url = `${location.origin}${path}#${id}`;
    history.replaceState(history.state, "", `${path}#${id}`);
    navigator.clipboard?.writeText(url).then(
      () => toast.success("Link copied"),
      () => toast.error("Could not copy the link"),
    );
  };
  return (
    <Tag id={id} className="docs-heading group">
      {children}
      {id && (
        <button
          type="button"
          onClick={copy}
          className="docs-anchor docs-noprint"
          title="Copy a link to this section"
          aria-label="Copy a link to this section"
        >
          <Link2 className="size-4" aria-hidden />
        </button>
      )}
    </Tag>
  );
}

/* ---------- Callouts ---------- */

const calloutMeta: Record<CalloutKind, { label: string; icon: ReactNode }> = {
  note: { label: "Note", icon: <Info className="size-4" aria-hidden /> },
  tip: { label: "Tip", icon: <Lightbulb className="size-4" aria-hidden /> },
  important: {
    label: "Important",
    icon: <MessageSquareWarning className="size-4" aria-hidden />,
  },
  warning: {
    label: "Warning",
    icon: <AlertTriangle className="size-4" aria-hidden />,
  },
  caution: { label: "Caution", icon: <Flame className="size-4" aria-hidden /> },
};

function calloutKind(className?: string): CalloutKind {
  const m = /docs-callout-(\w+)/.exec(className ?? "");
  return (m && (m[1] as CalloutKind) in calloutMeta ? m[1] : "note") as CalloutKind;
}

function Callout({ kind, children }: { kind: CalloutKind; children: ReactNode }) {
  const meta = calloutMeta[kind];
  return (
    <aside className={cn("docs-callout", `docs-callout-${kind}`)} role="note">
      <div className="docs-callout-title">
        {meta.icon}
        {meta.label}
      </div>
      <div className="docs-callout-body">{children}</div>
    </aside>
  );
}

/* ---------- Figures ---------- */

function Figure({ src, alt, caption }: { src: string; alt: string; caption?: string | null }) {
  const [zoom, setZoom] = useState(false);
  const name = imageName(src);
  const svg = name ? images.get(name) : undefined;
  if (!svg) {
    return (
      <span className="docs-missing" role="img" aria-label={alt}>
        Missing diagram: {src}
      </span>
    );
  }
  return (
    <figure className="docs-figure">
      <div className="docs-figure-frame">
        <div
          className="docs-svg docs-zoomable"
          role="img"
          aria-label={alt}
          title="Click to enlarge"
          onClick={() => setZoom(true)}
          dangerouslySetInnerHTML={{ __html: svg }}
        />
        <button
          type="button"
          className="docs-figure-zoom docs-noprint"
          onClick={() => setZoom(true)}
          title="Enlarge"
          aria-label={`Enlarge: ${alt}`}
        >
          <Maximize2 className="size-4" aria-hidden />
        </button>
      </div>
      {caption && <figcaption>{caption}</figcaption>}
      {zoom && (
        <Dialog open={zoom} onOpenChange={setZoom} title={caption || alt} full>
          <div className="docs-root docs-zoom">
            <div className="docs-svg" role="img" aria-label={alt} dangerouslySetInnerHTML={{ __html: zoomable(svg) }} />
          </div>
        </Dialog>
      )}
    </figure>
  );
}

/** A second copy of a diagram needs its own ids. */
function zoomable(svg: string) {
  return svg
    .replace(/\bid="([^"]+)"/g, 'id="zoom-$1"')
    .replace(/url\(#([^)]+)\)/g, "url(#zoom-$1)")
    .replace(/(xlink:href|href)="#([^"]+)"/g, '$1="#zoom-$2"');
}

/* ---------- Code ---------- */

function CodeBlock({ node }: { node?: Element }) {
  const [copied, setCopied] = useState(false);
  const code = node?.children.find(
    (c): c is Element => c.type === "element" && c.tagName === "code",
  );
  const classes = code?.properties?.className;
  const lang =
    (Array.isArray(classes) ? classes : [])
      .map(String)
      .find((c) => c.startsWith("language-"))
      ?.slice(9) ?? "";
  const source = text(code?.children ?? []).replace(/\n$/, "");
  const copy = () =>
    navigator.clipboard?.writeText(source).then(() => {
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    });
  return (
    <div className="docs-code">
      <div className="docs-code-bar">
        <span>{lang || "text"}</span>
        <button type="button" onClick={copy} className="docs-noprint" aria-label="Copy code">
          {copied ? <Check className="size-3.5" aria-hidden /> : <Copy className="size-3.5" aria-hidden />}
          {copied ? "Copied" : "Copy"}
        </button>
      </div>
      <pre>
        <code>
          {highlight(source, lang).map((t, i) =>
            t.kind ? (
              <span key={i} className={`tok-${t.kind}`}>
                {t.text}
              </span>
            ) : (
              t.text
            ),
          )}
        </code>
      </pre>
    </div>
  );
}
