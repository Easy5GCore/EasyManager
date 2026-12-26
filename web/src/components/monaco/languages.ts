// The one language Monaco does not ship that EasyManager shows: Erlang terms (the AAA's aaa.config). YAML comes from
// Monaco's own basic-languages (imported in monaco-slim.js). Tokens use the names the themes colour (themes.ts).
import * as monaco from "monaco-editor";
import { ETERM_LANGUAGE, LANG_ETERM } from "@/lib/rawedit";

monaco.languages.register({ id: LANG_ETERM, aliases: ["Erlang Terms"], extensions: [".config"] });
monaco.languages.setMonarchTokensProvider(LANG_ETERM, ETERM_LANGUAGE as monaco.languages.IMonarchLanguage);
monaco.languages.setLanguageConfiguration(LANG_ETERM, {
  comments: { lineComment: "%" },
  brackets: [["{", "}"], ["[", "]"], ["(", ")"]],
  autoClosingPairs: [{ open: "{", close: "}" }, { open: "[", close: "]" }, { open: "(", close: ")" }, { open: '"', close: '"', notIn: ["string", "comment"] }],
});
