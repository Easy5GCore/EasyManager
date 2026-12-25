// The editor themes, in the app's palette (index.css tokens): keys and
// directive names in the accent blue, strings green (ok), numbers pink,
// booleans and null orange (warn), anchors, aliases and tags violet, block
// names bold teal (info), comments subtle and italic. The dark editor sits
// on the canvas like the other code wells, the light one on the surface.
//
// Token names come from the grammars in languages.ts and from Monaco's
// (YAML: type, string, number, keyword, comment, operators, tag, namespace,
// meta.directive, delimiter; JSON: string.key, string.value, keyword; XML:
// tag, attribute.name, attribute.value, metatag). A rule matches a token and
// its dotted refinements (type matches type.yaml).
import * as monaco from "monaco-editor";

type Palette = {
  fg: string;
  muted: string;
  subtle: string;
  accent: string;
  ok: string;
  pink: string;
  warn: string;
  violet: string;
  info: string;
  err: string;
  secret: string;
  fn: string;
};

function rules(p: Palette): monaco.editor.ITokenThemeRule[] {
  return [
    { token: "comment", foreground: p.subtle, fontStyle: "italic" },
    // Keys, directives, statements, record types
    { token: "type", foreground: p.accent },
    { token: "variable.core", foreground: p.accent },
    { token: "string.key", foreground: p.accent },
    { token: "attribute.name", foreground: p.info },
    // Values
    { token: "string", foreground: p.ok },
    { token: "attribute.value", foreground: p.ok },
    { token: "string.escape", foreground: p.info },
    { token: "string.invalid", foreground: p.err },
    { token: "number", foreground: p.pink },
    { token: "keyword.yaml", foreground: p.warn },
    { token: "keyword.json", foreground: p.warn },
    { token: "keyword.bool", foreground: p.warn },
    { token: "constant", foreground: p.warn },
    // Structure
    { token: "keyword", foreground: p.violet },
    { token: "keyword.section", foreground: p.info, fontStyle: "bold" },
    { token: "keyword.module", foreground: p.info },
    { token: "keyword.directive", foreground: p.violet, fontStyle: "bold" },
    { token: "keyword.class", foreground: p.violet },
    { token: "meta", foreground: p.violet },
    { token: "metatag", foreground: p.violet },
    { token: "tag", foreground: p.violet },
    { token: "namespace", foreground: p.violet },
    { token: "attribute", foreground: p.info },
    { token: "entity.name", foreground: p.info },
    { token: "variable", foreground: p.info },
    { token: "variable.pv", foreground: p.secret },
    { token: "function", foreground: p.fn },
    { token: "predefined", foreground: p.fn },
    { token: "operator", foreground: p.muted },
    { token: "operators", foreground: p.muted },
    { token: "delimiter", foreground: p.muted },
    { token: "identifier", foreground: p.fg },
  ];
}

const DARK: Palette = {
  fg: "e6ebf2",
  muted: "9aa6b8",
  subtle: "6b778b",
  accent: "6a9dff",
  ok: "4ade80",
  pink: "f472b6",
  warn: "fbbf24",
  violet: "b197fc",
  info: "22d3ee",
  err: "f87171",
  secret: "fbbf24",
  fn: "82d2ff",
};

const LIGHT: Palette = {
  fg: "0f172a",
  muted: "5b6678",
  subtle: "8a94a6",
  accent: "1d4ed8",
  ok: "15803d",
  pink: "be185d",
  warn: "b45309",
  violet: "7c3aed",
  info: "0e7490",
  err: "c62828",
  secret: "a16207",
  fn: "0369a1",
};

monaco.editor.defineTheme("easymanager-dark", {
  base: "vs-dark",
  inherit: true,
  rules: rules(DARK),
  colors: {
    "editor.background": "#0b0f17",
    "editor.foreground": "#e6ebf2",
    "editorLineNumber.foreground": "#4a5871",
    "editorLineNumber.activeForeground": "#9aa6b8",
    "editor.lineHighlightBackground": "#121824",
    "editor.lineHighlightBorder": "#00000000",
    "editor.selectionBackground": "#24406e",
    "editor.inactiveSelectionBackground": "#1a2a45",
    "editor.findMatchBackground": "#4f8cff55",
    "editor.findMatchHighlightBackground": "#4f8cff26",
    "editor.wordHighlightBackground": "#4f8cff1f",
    "editorCursor.foreground": "#4f8cff",
    "editorIndentGuide.background1": "#1c2433",
    "editorIndentGuide.activeBackground1": "#33415a",
    "editorBracketMatch.background": "#4f8cff22",
    "editorBracketMatch.border": "#4f8cff66",
    "editorGutter.background": "#0b0f17",
    "editorWidget.background": "#121824",
    "editorWidget.border": "#243044",
    "editorHoverWidget.background": "#121824",
    "editorHoverWidget.border": "#243044",
    "editorSuggestWidget.background": "#121824",
    "editorSuggestWidget.border": "#243044",
    "editorSuggestWidget.selectedBackground": "#15233d",
    "editorSuggestWidget.highlightForeground": "#6a9dff",
    "editorStickyScroll.background": "#0b0f17",
    "editorStickyScrollHover.background": "#121824",
    "editorError.foreground": "#f87171",
    "editorWarning.foreground": "#fbbf24",
    "editorInfo.foreground": "#22d3ee",
    "quickInput.background": "#121824",
    "list.activeSelectionBackground": "#15233d",
    "list.hoverBackground": "#171e2c",
    "diffEditor.insertedTextBackground": "#16a34a33",
    "diffEditor.removedTextBackground": "#dc262633",
    "diffEditor.insertedLineBackground": "#16a34a1a",
    "diffEditor.removedLineBackground": "#dc26261a",
    "scrollbarSlider.background": "#33415a88",
    "scrollbarSlider.hoverBackground": "#33415aaa",
    "minimap.background": "#0b0f17",
  },
});

monaco.editor.defineTheme("easymanager-light", {
  base: "vs",
  inherit: true,
  rules: rules(LIGHT),
  colors: {
    "editor.background": "#ffffff",
    "editor.foreground": "#0f172a",
    "editorLineNumber.foreground": "#a3adbd",
    "editorLineNumber.activeForeground": "#5b6678",
    "editor.lineHighlightBackground": "#f4f6f9",
    "editor.lineHighlightBorder": "#00000000",
    "editor.selectionBackground": "#cfe0ff",
    "editor.inactiveSelectionBackground": "#e7efff",
    "editor.findMatchBackground": "#2563eb40",
    "editor.findMatchHighlightBackground": "#2563eb1f",
    "editor.wordHighlightBackground": "#2563eb14",
    "editorCursor.foreground": "#2563eb",
    "editorIndentGuide.background1": "#eef2f7",
    "editorIndentGuide.activeBackground1": "#c5ced9",
    "editorBracketMatch.background": "#2563eb14",
    "editorBracketMatch.border": "#2563eb55",
    "editorGutter.background": "#ffffff",
    "editorWidget.background": "#ffffff",
    "editorWidget.border": "#dde3ea",
    "editorHoverWidget.background": "#ffffff",
    "editorHoverWidget.border": "#dde3ea",
    "editorSuggestWidget.background": "#ffffff",
    "editorSuggestWidget.border": "#dde3ea",
    "editorSuggestWidget.selectedBackground": "#e7efff",
    "editorSuggestWidget.highlightForeground": "#1d4ed8",
    "editorStickyScroll.background": "#ffffff",
    "editorStickyScrollHover.background": "#f4f6f9",
    "editorError.foreground": "#c62828",
    "editorWarning.foreground": "#b45309",
    "editorInfo.foreground": "#0e7490",
    "quickInput.background": "#ffffff",
    "list.activeSelectionBackground": "#e7efff",
    "list.hoverBackground": "#f4f6f9",
    "diffEditor.insertedTextBackground": "#16a34a26",
    "diffEditor.removedTextBackground": "#dc262626",
    "diffEditor.insertedLineBackground": "#16a34a14",
    "diffEditor.removedLineBackground": "#dc262614",
    "scrollbarSlider.background": "#c5ced988",
    "scrollbarSlider.hoverBackground": "#c5ced9cc",
    "minimap.background": "#ffffff",
  },
});
