// Client-side search over the documentation: titles, summaries, headings,
// tags and text. Every query word must match somewhere in a page; a title
// hit outranks a heading hit, which outranks a tag, the summary and the
// text. A result links to the heading whose text matches best.

import { textSections, type DocPage, type Heading } from "./model.ts";

type Entry = {
  page: DocPage;
  title: string;
  summary: string;
  tags: string[];
  sections: { heading?: Heading; text: string; lower: string; head: string }[];
};

export type SearchIndex = Entry[];

export type SearchResult = {
  page: DocPage;
  /** The heading the best match sits under, if any. */
  heading?: Heading;
  /** "/docs/<section>/<slug>" plus "#anchor" for a heading match. */
  href: string;
  score: number;
  /** Text around the first match; ranges of `snippet` to highlight. */
  snippet: string;
  marks: [number, number][];
};

export function buildIndex(pages: DocPage[]): SearchIndex {
  return pages.map((page) => ({
    page,
    title: page.title.toLowerCase(),
    summary: (page.summary ?? "").toLowerCase(),
    tags: page.tags.map((t) => t.toLowerCase()),
    sections: textSections(page.body).map((s) => ({
      heading: s.heading,
      text: s.text,
      lower: s.text.toLowerCase(),
      head: (s.heading?.text ?? "").toLowerCase(),
    })),
  }));
}

/** Query words: lower case, split at spaces; "WITH_IPSEC" stays one word. */
export function terms(query: string): string[] {
  return [
    ...new Set(
      query
        .toLowerCase()
        .split(/[\s,;"']+/)
        .map((t) => t.replace(/^[^\p{L}\p{N}]+|[^\p{L}\p{N}*]+$/gu, ""))
        .filter((t) => t.length > 0),
    ),
  ];
}

const wordStart = (hay: string, t: string) => {
  let i = hay.indexOf(t);
  while (i >= 0) {
    if (i === 0 || !/[\p{L}\p{N}]/u.test(hay[i - 1])) return true;
    i = hay.indexOf(t, i + 1);
  }
  return false;
};

const count = (hay: string, t: string, cap: number) => {
  let n = 0;
  for (let i = hay.indexOf(t); i >= 0 && n < cap; i = hay.indexOf(t, i + t.length)) n++;
  return n;
};

/** Points for one word in one text: a word start is worth more. */
const hit = (hay: string, t: string, w: number) =>
  !hay ? 0 : wordStart(hay, t) ? w : hay.includes(t) ? w * 0.4 : 0;

export function search(index: SearchIndex, query: string, limit = 20): SearchResult[] {
  const ts = terms(query);
  if (ts.length === 0) return [];
  const phrase = ts.length > 1 ? ts.join(" ") : "";
  const out: SearchResult[] = [];
  for (const e of index) {
    let score = 0;
    let all = true;
    for (const t of ts) {
      let s = 0;
      s += hit(e.title, t, 12);
      if (e.tags.some((g) => g === t)) s += 6;
      else if (e.tags.some((g) => g.startsWith(t))) s += 4;
      s += hit(e.summary, t, 3);
      let best = 0;
      let body = 0;
      for (const sec of e.sections) {
        best = Math.max(best, hit(sec.head, t, 6));
        body += count(sec.lower, t, 6);
      }
      s += best + Math.min(body, 12) * 0.35;
      if (s === 0) {
        all = false;
        break;
      }
      score += s;
    }
    if (!all) continue;
    if (phrase) {
      if (e.title.includes(phrase)) score += 15;
      else if (e.sections.some((s) => s.head.includes(phrase))) score += 8;
      else if (e.summary.includes(phrase) || e.sections.some((s) => s.lower.includes(phrase))) score += 4;
    }
    if (ts.length === 1 && e.title === ts[0]) score += 10;

    // The section to open and quote: where the words weigh most.
    let pick = 0;
    let pickScore = -1;
    e.sections.forEach((sec, i) => {
      let s = 0;
      for (const t of ts) {
        s += hit(sec.head, t, 5) + Math.min(count(sec.lower, t, 4), 4);
        if (!sec.lower.includes(t) && !sec.head.includes(t)) s -= 3;
      }
      if (phrase && sec.lower.includes(phrase)) s += 4;
      if (s > pickScore) {
        pickScore = s;
        pick = i;
      }
    });
    const sec = e.sections[pick];
    const titleHit = ts.every((t) => e.title.includes(t));
    const heading = !titleHit && pickScore > 0 ? sec?.heading : undefined;
    const source = sec && pickScore > 0 ? sec.text : e.page.summary ?? sec?.text ?? "";
    const { snippet, marks } = makeSnippet(source, ts);
    out.push({
      page: e.page,
      heading,
      href: e.page.path + (heading ? `#${heading.id}` : ""),
      score,
      snippet,
      marks,
    });
  }
  return out
    .sort((a, b) => b.score - a.score || a.page.title.localeCompare(b.page.title))
    .slice(0, limit);
}

const isStart = (s: string, i: number) => i === 0 || !/[\p{L}\p{N}]/u.test(s[i - 1]);

/** The first occurrence of t at a word start, else the first anywhere. */
function firstAt(s: string, t: string): number {
  const any = s.indexOf(t);
  for (let i = any; i >= 0; i = s.indexOf(t, i + 1)) if (isStart(s, i)) return i;
  return any;
}

/** About `width` characters around the first word found, with the matches. */
export function makeSnippet(
  text: string,
  ts: string[],
  width = 160,
): { snippet: string; marks: [number, number][] } {
  const lower = text.toLowerCase();
  let first = -1;
  for (const t of ts) {
    const i = firstAt(lower, t);
    if (i >= 0 && (first < 0 || i < first)) first = i;
  }
  let start = first < 0 ? 0 : Math.max(0, first - Math.floor(width / 3));
  if (start > 0) {
    const sp = text.lastIndexOf(" ", start);
    start = sp > start - 20 && sp >= 0 ? sp + 1 : start;
  }
  let end = Math.min(text.length, start + width);
  if (end < text.length) {
    const sp = text.indexOf(" ", end);
    end = sp >= 0 && sp < end + 20 ? sp : end;
  }
  const pre = start > 0 ? "… " : "";
  const post = end < text.length ? " …" : "";
  const snippet = pre + text.slice(start, end) + post;
  const sl = snippet.toLowerCase();
  const marks: [number, number][] = [];
  for (const t of ts) {
    // Word starts only ("ports", not "supports"), unless that finds none.
    const all: number[] = [];
    for (let i = sl.indexOf(t); i >= 0; i = sl.indexOf(t, i + t.length)) all.push(i);
    const starts = all.filter((i) => isStart(sl, i));
    for (const i of starts.length ? starts : all) marks.push([i, i + t.length]);
  }
  marks.sort((a, b) => a[0] - b[0]);
  const merged: [number, number][] = [];
  for (const m of marks) {
    const last = merged[merged.length - 1];
    if (last && m[0] <= last[1]) last[1] = Math.max(last[1], m[1]);
    else merged.push([m[0], m[1]]);
  }
  return { snippet, marks: merged };
}
