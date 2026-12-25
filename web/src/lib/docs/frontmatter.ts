// Front matter of the built-in documentation pages (web/src/docs).
//
// A YAML subset, enough for the documented keys: "key: value" lines, lists
// as "[a, b]" or as "- item" lines under the key, single or double quotes,
// numbers, "#" comments. Pure: used by the viewer, by the Vite plugin that
// builds the light page index (vite.config.ts) and by the tests.

export type FrontValue = string | number | boolean | string[];
export type FrontMatter = Record<string, FrontValue>;

const FENCE = /^---[ \t]*\r?\n([\s\S]*?)\r?\n---[ \t]*(?:\r?\n|$)/;

/** Splits a page into its front matter and its markdown body. */
export function parseFrontMatter(raw: string): {
  data: FrontMatter;
  body: string;
} {
  const src = raw.replace(/^﻿/, "");
  const m = FENCE.exec(src);
  if (!m) return { data: {}, body: src };
  return { data: parseBlock(m[1]), body: src.slice(m[0].length) };
}

function parseBlock(block: string): FrontMatter {
  const data: FrontMatter = {};
  const pending = new Set<string>(); // "key:" lines with no list item yet
  let listKey: string | null = null;
  for (const line of block.split(/\r?\n/)) {
    if (!line.trim() || line.trim().startsWith("#")) continue;
    const item = /^\s*-\s+(.*)$/.exec(line);
    if (item && listKey) {
      (data[listKey] as string[]).push(String(scalar(stripComment(item[1]))));
      pending.delete(listKey);
      continue;
    }
    const kv = /^([A-Za-z0-9_-]+)\s*:\s*(.*)$/.exec(line);
    if (!kv) continue;
    const [, key, rest] = kv;
    const value = stripComment(rest).trim();
    listKey = null;
    if (value === "") {
      // A block list may follow.
      data[key] = [];
      listKey = key;
      pending.add(key);
    } else if (value.startsWith("[") && value.endsWith("]")) {
      data[key] = splitList(value.slice(1, -1)).map((v) => String(scalar(v)));
    } else {
      data[key] = scalar(value);
    }
  }
  for (const k of pending) data[k] = "";
  return data;
}

/** Drops a trailing " # comment" outside quotes. */
function stripComment(s: string): string {
  let q: string | null = null;
  for (let i = 0; i < s.length; i++) {
    const c = s[i];
    if (q) {
      if (c === q) q = null;
    } else if (c === '"' || c === "'") {
      q = c;
    } else if (c === "#" && (i === 0 || /\s/.test(s[i - 1]))) {
      return s.slice(0, i);
    }
  }
  return s;
}

/** Splits "a, 'b, c', d" at the commas outside quotes. */
function splitList(s: string): string[] {
  const out: string[] = [];
  let cur = "";
  let q: string | null = null;
  for (const c of s) {
    if (q) {
      if (c === q) q = null;
      cur += c;
    } else if (c === '"' || c === "'") {
      q = c;
      cur += c;
    } else if (c === ",") {
      out.push(cur);
      cur = "";
    } else {
      cur += c;
    }
  }
  out.push(cur);
  return out.map((v) => v.trim()).filter((v) => v !== "");
}

function scalar(raw: string): string | number | boolean {
  const v = raw.trim();
  if (
    v.length >= 2 &&
    ((v.startsWith('"') && v.endsWith('"')) ||
      (v.startsWith("'") && v.endsWith("'")))
  ) {
    const inner = v.slice(1, -1);
    return v.startsWith('"')
      ? inner.replace(/\\"/g, '"').replace(/\\\\/g, "\\")
      : inner.replace(/''/g, "'");
  }
  if (/^-?\d+(\.\d+)?$/.test(v)) return Number(v);
  if (v === "true") return true;
  if (v === "false") return false;
  return v;
}

/** The documented page keys, read from parsed front matter. */
export type PageMeta = {
  title: string;
  summary?: string;
  order: number;
  settings: string[];
  routes: string[];
  tags: string[];
};

export type SectionMeta = {
  title: string;
  order: number;
  icon?: string;
};

const list = (v: FrontValue | undefined): string[] =>
  Array.isArray(v) ? v : typeof v === "string" && v ? [v] : [];

export function pageMeta(data: FrontMatter): PageMeta {
  return {
    title: typeof data.title === "string" ? data.title : String(data.title ?? ""),
    summary: typeof data.summary === "string" ? data.summary : undefined,
    order: typeof data.order === "number" ? data.order : 1000,
    settings: list(data.settings),
    routes: list(data.routes),
    tags: list(data.tags),
  };
}

export function sectionMeta(data: FrontMatter, id: string): SectionMeta {
  return {
    title: typeof data.title === "string" ? data.title : id,
    order: typeof data.order === "number" ? data.order : 1000,
    icon: typeof data.icon === "string" ? data.icon : undefined,
  };
}
