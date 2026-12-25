// A small syntax highlighter for the code blocks of the documentation:
// comments, strings, keys, numbers and keywords of the languages the pages
// use. Tokens carry a class; the viewer's stylesheet colours them from the
// theme, so they follow light and dark.

export type Token = { text: string; kind?: TokenKind };
export type TokenKind =
  | "comment"
  | "string"
  | "number"
  | "keyword"
  | "key"
  | "variable"
  | "section"
  | "punct"
  | "meta";

type Rule = [RegExp, TokenKind];

const r = (src: string, kind: TokenKind, flags = ""): Rule => [
  new RegExp(src, "y" + flags),
  kind,
];

const STRINGS: Rule[] = [
  r(`"(?:[^"\\\\\\n]|\\\\.)*"`, "string"),
  r(`'(?:[^'\\\\\\n]|\\\\.)*'`, "string"),
];
const NUMBER = r(`\\b\\d+(?:\\.\\d+)*\\b`, "number");

const shell: Rule[] = [
  r(`(?:^|(?<=\\s))#.*`, "comment", "m"),
  ...STRINGS,
  r(`\\$\\{[^}]*\\}|\\$[A-Za-z_][A-Za-z0-9_]*`, "variable"),
  r(`^\\s*(?:\\$|#)\\s(?=\\S)`, "meta", "m"),
  r(`^\\s*(?:sudo\\s+)?[A-Za-z0-9_./-]+(?=\\s|$)`, "keyword", "m"),
  r(`(?<=\\s)--?[A-Za-z0-9][A-Za-z0-9-]*`, "key"),
  r(`\\|\\||&&|[|;]`, "punct"),
];

const yaml: Rule[] = [
  r(`#.*`, "comment"),
  r(`^\\s*(?:-\\s+)?[A-Za-z0-9_.@/-]+(?=\\s*:(?:\\s|$))`, "key", "m"),
  ...STRINGS,
  r(`\\b(?:true|false|null|yes|no)\\b`, "keyword"),
  NUMBER,
];

const ini: Rule[] = [
  r(`^\\s*[;#].*`, "comment", "m"),
  r(`^\\s*\\[[^\\]\\n]+\\]`, "section", "m"),
  r(`^\\s*[A-Za-z0-9_.@-]+(?=\\s*=)`, "key", "m"),
  ...STRINGS,
  NUMBER,
];

const json: Rule[] = [
  r(`"(?:[^"\\\\\\n]|\\\\.)*"(?=\\s*:)`, "key"),
  ...STRINGS,
  r(`\\b(?:true|false|null)\\b`, "keyword"),
  r(`-?\\b\\d+(?:\\.\\d+)?(?:[eE][+-]?\\d+)?\\b`, "number"),
  r(`[{}\\[\\],:]`, "punct"),
];

const sql: Rule[] = [
  r(`--.*`, "comment"),
  ...STRINGS,
  r(
    `\\b(?:select|from|where|and|or|not|insert|into|values|update|set|delete|join|left|inner|on|as|order|by|group|limit|create|table|null|is|in|like)\\b`,
    "keyword",
    "i",
  ),
  NUMBER,
];

const sip: Rule[] = [
  r(`^(?:[A-Z]+ \\S+ SIP/2\\.0|SIP/2\\.0 \\d{3}.*)$`, "keyword", "m"),
  r(`^[A-Za-z][A-Za-z0-9-]*(?=:)`, "key", "m"),
  r(`^[a-z]=`, "key", "m"),
  r(`<[^>\\n]*>`, "string"),
  r(`;[a-z0-9-]+(?==)`, "variable", "i"),
];

const LANGS: Record<string, Rule[]> = {
  sh: shell,
  bash: shell,
  shell,
  console: shell,
  yaml,
  yml: yaml,
  ini,
  conf: ini,
  toml: ini,
  json,
  sql,
  sip,
  http: sip,
  sdp: sip,
};

export const knownLanguage = (lang: string) => lang.toLowerCase() in LANGS;

export function highlight(code: string, lang: string): Token[] {
  const rules = LANGS[lang.toLowerCase()];
  if (!rules) return [{ text: code }];
  const out: Token[] = [];
  let plain = "";
  let i = 0;
  const flush = () => {
    if (plain) out.push({ text: plain });
    plain = "";
  };
  outer: while (i < code.length) {
    for (const [re, kind] of rules) {
      re.lastIndex = i;
      const m = re.exec(code);
      if (m && m[0].length > 0) {
        flush();
        out.push({ text: m[0], kind });
        i += m[0].length;
        continue outer;
      }
    }
    plain += code[i++];
  }
  flush();
  return out;
}
