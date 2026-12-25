// Vite aliases the bare "monaco-editor" import to this module so the bundle
// carries only the editor core and JSON, the one language EasyManager shows
// (the full entry adds TypeScript, HTML and CSS services and ~60 grammars).
export * from 'monaco-editor/esm/vs/editor/edcore.main.js'
import 'monaco-editor/esm/vs/language/json/monaco.contribution.js'
