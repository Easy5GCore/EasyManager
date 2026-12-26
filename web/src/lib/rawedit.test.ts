// Run: npm --prefix web test. The raw views of the ePDG and AAA settings use Monaco with YAML and Erlang terms.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { ETERM_LANGUAGE, LANG_ETERM, LANG_YAML, rawLanguage } from "./rawedit.ts";

const src = (p: string) => readFileSync(new URL(p, import.meta.url), "utf8");

test("the ePDG's files are YAML and the AAA's are Erlang terms", () => {
  assert.equal(rawLanguage("epdg"), LANG_YAML);
  assert.equal(rawLanguage("aaa"), LANG_ETERM);
  assert.equal(LANG_YAML, "yaml");
});

test("the editor wiring: YAML is bundled, the Erlang-term language is registered with the theme setup, the pages use the editor", () => {
  assert.match(src("../components/monaco/monaco-slim.js"), /basic-languages\/yaml\/yaml\.contribution\.js/);
  assert.match(src("../components/monaco/setup.ts"), /import "\.\/languages";/);
  assert.match(src("../components/monaco/setup.ts"), /import "\.\/themes";/);
  const langs = src("../components/monaco/languages.ts");
  assert.match(langs, /register\(\{ id: LANG_ETERM/);
  assert.match(langs, /setMonarchTokensProvider\(LANG_ETERM/);
  const ed = src("../components/monaco/editors.tsx");
  assert.match(ed, /export function RawEditor/);
  assert.match(ed, /easymanager-dark" : "easymanager-light"/, "the products' theme");
  const view = src("../components/console/EpdgViews.tsx");
  assert.match(view, /<RawEditor label="Overrides file" language=\{rawLanguage\(kind\)\}/);
  assert.doesNotMatch(view, /<Textarea aria-label="Overrides file"/, "the raw overrides are not a textarea any more");
  assert.match(view, /<DiffViewer original=\{diffBase\} modified=\{primary\.effective_text\} language=\{rawLanguage\(kind\)\}/, "the read-only diff of kit against effective values stays, in the file's language");
  assert.match(view, /overrides_text: rawText \?\? ""/, "saving sends the editor's text");
  assert.match(view, /hash: n === primaryNode \? q\.data\?\.\[n\]\?\.hash : undefined/, "the stale-hash check still rides with the save");
});

/** lex runs the root rules over a line the way Monarch does (the first rule that matches at the position wins). */
function lex(line: string): [string, string][] {
  const rules = ETERM_LANGUAGE.tokenizer.root as unknown as [RegExp, string | { token?: string; cases?: Record<string, string> }][];
  const out: [string, string][] = [];
  let at = 0;
  let inString = false;
  while (at < line.length) {
    if (inString) {
      const re = /([^\\"]+|\\.|")/y;
      re.lastIndex = at;
      const m = re.exec(line)!;
      out.push([m[0], m[0] === '"' ? "string.quote" : m[0].startsWith("\\") ? "string.escape" : "string"]);
      if (m[0] === '"') inString = false;
      at += m[0].length;
      continue;
    }
    let hit = false;
    for (const [rx, tok] of rules) {
      const re = new RegExp(rx.source, "y");
      re.lastIndex = at;
      const m = re.exec(line);
      if (!m || m[0] === "") continue;
      const t = typeof tok === "string" ? tok : tok.cases ? ((ETERM_LANGUAGE.keywords as string[]).includes(m[0]) ? "keyword" : "variable") : (tok.token ?? "");
      if (m[0] === '"') inString = true;
      out.push([m[0], t]);
      at += m[0].length;
      hit = true;
      break;
    }
    assert.ok(hit, `no rule for ${line.slice(at)}`);
  }
  return out.filter(([, t]) => t !== "white");
}

test("the Erlang-term tokenizer colours comments, strings, numbers and keys", () => {
  assert.deepEqual(lex("%% a comment"), [["%% a comment", "comment"]]);
  assert.deepEqual(lex("# an override"), [["# an override", "comment"]]);
  assert.deepEqual(lex('{origin_host, "aaa.example"},'), [["{", "@brackets"], ["origin_host", "type"], [",", "delimiter"], ['"', "string.quote"], ["aaa.example", "string"], ['"', "string.quote"], ["}", "@brackets"], [",", "delimiter"]]);
  assert.deepEqual(lex("{listen_port, 3868}"), [["{", "@brackets"], ["listen_port", "type"], [",", "delimiter"], ["3868", "number"], ["}", "@brackets"]]);
  assert.deepEqual(lex("diameter.listen_port = 3869"), [["diameter.listen_port", "type"], ["=", "operators"], ["3869", "number"]]);
  assert.deepEqual(lex("{proto, tcp}").map(([, t]) => t), ["@brackets", "type", "delimiter", "variable", "@brackets"]);
});

test("every rule of the tokenizer compiles", () => {
  for (const [re] of ETERM_LANGUAGE.tokenizer.root as unknown as [RegExp, unknown][]) assert.ok(new RegExp(re.source));
});
