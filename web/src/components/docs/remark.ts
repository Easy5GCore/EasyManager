// remark plugins of the documentation viewer: heading anchors (the same ids
// as extractHeadings in lib/docs/model) and GitHub callouts ("> [!NOTE]").

import type { Blockquote, Heading, Paragraph, Root, RootContent, Text } from "mdast";
import { slugger } from "../../lib/docs/model.ts";

type Node = Root | RootContent;

function walk(node: Node, fn: (n: Node) => void) {
  fn(node);
  if ("children" in node) for (const c of node.children) walk(c as Node, fn);
}

/** Plain text of a heading, as plainInline gives it for the raw line. */
export function headingText(node: Node): string {
  if (node.type === "text" || node.type === "inlineCode") return node.value;
  if (node.type === "html") return "";
  if ("children" in node) {
    return (node.children as Node[]).map(headingText).join("");
  }
  return "";
}

export function remarkHeadingIds() {
  return (tree: Root) => {
    const slug = slugger();
    walk(tree, (n) => {
      if (n.type !== "heading") return;
      const h = n as Heading;
      const id = slug(headingText(h).trim());
      h.data = { ...h.data, hProperties: { ...(h.data?.hProperties ?? {}), id } };
    });
  };
}

export const CALLOUTS = ["note", "tip", "important", "warning", "caution"] as const;
export type CalloutKind = (typeof CALLOUTS)[number];

const MARK = /^\s*\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\][ \t]*\r?\n?/i;

export function remarkCallouts() {
  return (tree: Root) => {
    walk(tree, (n) => {
      if (n.type !== "blockquote") return;
      const bq = n as Blockquote;
      const first = bq.children[0];
      if (!first || first.type !== "paragraph") return;
      const p = first as Paragraph;
      // The marker may span several text nodes ("[", "!NOTE", "]").
      let lead = "";
      for (const c of p.children) {
        if (c.type !== "text") break;
        lead += c.value;
        if (lead.length > 16) break;
      }
      const m = MARK.exec(lead);
      if (!m) return;
      let rest = m[0].length;
      while (rest > 0 && p.children[0]?.type === "text") {
        const t = p.children[0] as Text;
        if (t.value.length <= rest) {
          rest -= t.value.length;
          p.children.shift();
        } else {
          t.value = t.value.slice(rest);
          rest = 0;
        }
      }
      if (p.children[0]?.type === "break") p.children.shift();
      if (p.children.length === 0) bq.children.shift();
      const kind = m[1].toLowerCase();
      bq.data = {
        ...bq.data,
        hName: "aside",
        hProperties: { className: ["docs-callout", `docs-callout-${kind}`] },
      };
    });
  };
}
