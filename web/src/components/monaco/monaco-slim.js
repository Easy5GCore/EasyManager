// Vite aliases the bare "monaco-editor" import to this module so the bundle
// carries only the editor core and JSON, the one language EasyManager shows
// plus YAML (the ePDG's epdg.yaml), INI and shell (the nodes' rendered unit, networkd and nftables files); the AAA's Erlang terms are registered in languages.ts
// (the full entry adds TypeScript, HTML and CSS services and ~60 grammars).
export * from 'monaco-editor/esm/vs/editor/edcore.main.js'
import 'monaco-editor/esm/vs/language/json/monaco.contribution.js'
import 'monaco-editor/esm/vs/basic-languages/yaml/yaml.contribution.js'
import 'monaco-editor/esm/vs/basic-languages/ini/ini.contribution.js'
import 'monaco-editor/esm/vs/basic-languages/shell/shell.contribution.js'
