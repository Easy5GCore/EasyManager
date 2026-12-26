// The raw (Advanced) views of the ePDG's and the AAA's own settings use the same Monaco editor and theme as the
// products' Advanced mode. This is which language each file gets, and the tokenizer of the AAA's Erlang-term text
// (Monaco ships no Erlang). Pure, so it is tested without a browser (rawedit.test.ts).

export type RawKind = "epdg" | "aaa";

/** The language ids: Monaco's own YAML, and the one registered here for aaa.config. */
export const LANG_YAML = "yaml";
export const LANG_ETERM = "eterm";

/** rawLanguage is the language of a stack's files: epdg.yaml and its overrides are YAML; aaa.config is Erlang terms. */
export function rawLanguage(kind: RawKind): string {
  return kind === "epdg" ? LANG_YAML : LANG_ETERM;
}

/** The Monarch tokenizer of Erlang terms and the AAA's "section.key = value" overrides: % and # comments, strings, numbers, atoms, tuples and lists. */
export const ETERM_LANGUAGE = {
  defaultToken: "",
  keywords: ["true", "false", "undefined", "infinity"],
  tokenizer: {
    root: [
      [/%.*$/, "comment"],
      [/#.*$/, "comment"],
      [/"/, { token: "string.quote", next: "@string" }],
      [/\$./, "string"],
      [/-?\d+\.\d+([eE][-+]?\d+)?/, "number"],
      [/-?\d+(#[0-9a-zA-Z]+)?/, "number"],
      // a dotted key (diameter.listen_port) before a plain atom
      [/[a-z][\w@]*(\.[a-z][\w@]*)+(?=\s*=)/, "type"],
      // the key of a {key, value} tuple
      [/(?<=\{\s*)[a-z][\w@]*(?=\s*,)/, "type"],
      [/[a-z][\w@]*/, { cases: { "@keywords": "keyword", "@default": "variable" } }],
      [/[A-Z_][\w@]*/, "variable.pv"],
      [/=/, "operators"],
      [/[{}()[\]]/, "@brackets"],
      [/[,.;:|]/, "delimiter"],
      [/\s+/, "white"],
    ],
    string: [
      [/[^\\"]+/, "string"],
      [/\\./, "string.escape"],
      [/"/, { token: "string.quote", next: "@pop" }],
    ],
  },
  brackets: [
    { open: "{", close: "}", token: "delimiter.curly" },
    { open: "[", close: "]", token: "delimiter.square" },
    { open: "(", close: ")", token: "delimiter.parenthesis" },
  ],
};
