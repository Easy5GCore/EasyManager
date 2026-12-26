// The read-only diff viewer the settings history opens. Monaco is bundled
// locally (the UI's CSP allows no CDNs); see setup.ts.
import { useEffect, useRef, useState } from "react";
import Editor, { DiffEditor, type DiffOnMount } from "@monaco-editor/react";
import { monaco } from "./setup";
import { Spinner } from "@/components/ui";
import { useTheme } from "@/lib/theme";
import { diffModelPaths, releaseDiffModels } from "@/lib/diffmodels";

const common: monaco.editor.IStandaloneEditorConstructionOptions = {
  fontFamily:
    "ui-monospace, SFMono-Regular, 'Cascadia Mono', 'Segoe UI Mono', Menlo, Consolas, monospace",
  fontSize: 13,
  lineHeight: 20,
  minimap: { enabled: true, scale: 1, renderCharacters: false },
  scrollBeyondLastLine: false,
  renderWhitespace: "boundary",
  smoothScrolling: true,
  automaticLayout: true,
  tabSize: 4,
  padding: { top: 8 },
  stickyScroll: { enabled: true },
  bracketPairColorization: { enabled: true },
};

// The Advanced editor's extras: guides, value completion inside quotes
// (quoted YAML values), widgets free of clipping parents.
let diffViewers = 0;

export function DiffViewer({
  original,
  modified,
  language,
  path,
  sideBySide = true,
}: {
  original: string;
  modified: string;
  language: string;
  /** The file shown; a different one starts at the top again. */
  path?: string;
  /** false shows one unified (inline) column. */
  sideBySide?: boolean;
}) {
  const [theme] = useTheme();
  const editorRef = useRef<monaco.editor.IStandaloneDiffEditor | null>(null);

  // Each viewer owns its two models, under URIs no other viewer uses.
  // @monaco-editor/react creates them on mount and sets their text in place
  // when the content changes. Its own cleanup would dispose them while the
  // editor still shows them, which Monaco reports as "TextModel got disposed
  // before DiffEditorWidget model got reset", so it keeps them
  // (keepCurrent*Model) and this releases them: detached from the editor
  // first, disposed once the editor is gone (see lib/diffmodels.ts). Found by
  // URI, they are released even if the viewer goes before onMount ran.
  const [paths] = useState(() => diffModelPaths(++diffViewers));
  useEffect(
    () => () => {
      const editor = editorRef.current;
      editorRef.current = null;
      const model = (path: string) =>
        monaco.editor.getModel(monaco.Uri.parse(path));
      releaseDiffModels(editor, [model(paths.original), model(paths.modified)]);
    },
    [paths],
  );

  useEffect(() => {
    editorRef.current?.getModifiedEditor().setScrollTop(0);
  }, [path]);

  const onMount: DiffOnMount = (editor) => {
    editorRef.current = editor;
  };

  return (
    <DiffEditor
      original={original}
      modified={modified}
      language={language}
      originalModelPath={paths.original}
      modifiedModelPath={paths.modified}
      keepCurrentOriginalModel
      keepCurrentModifiedModel
      onMount={onMount}
      theme={theme === "dark" ? "easymanager-dark" : "easymanager-light"}
      loading={<Spinner />}
      options={{
        ...common,
        readOnly: true,
        renderSideBySide: sideBySide,
        minimap: { enabled: false },
        hideUnchangedRegions: {
          enabled: true,
          contextLineCount: 3,
          minimumLineCount: 4,
        },
        renderOverviewRuler: true,
      }}
    />
  );
}

let rawEditors = 0;

/**
 * RawEditor is the Advanced raw view of a settings file (the ePDG's YAML, the AAA's Erlang terms): the products'
 * Monaco editor in EasyManager's theme. Each one owns its model under its own URI, so two editors on a page never
 * share text; the text is the caller's (value/onChange), so saving and the stale-hash handling stay with the page.
 */
export function RawEditor({
  value,
  onChange,
  language,
  readOnly = false,
  label,
  height = 340,
}: {
  value: string;
  onChange: (v: string) => void;
  language: string;
  readOnly?: boolean;
  /** The accessible name of the editor. */
  label: string;
  height?: number;
}) {
  const [theme] = useTheme();
  const [path] = useState(() => `inmemory://easymanager-raw/${++rawEditors}`);
  return (
    <div className="overflow-hidden rounded-md border border-line" style={{ height }} role="group" aria-label={label}>
      <Editor
        value={value}
        path={path}
        language={language}
        theme={theme === "dark" ? "easymanager-dark" : "easymanager-light"}
        onChange={(v) => onChange(v ?? "")}
        loading={<Spinner />}
        options={{
          ...common,
          readOnly,
          ariaLabel: label,
          tabSize: 2,
          insertSpaces: true,
          minimap: { enabled: false },
          renderValidationDecorations: "off",
          guides: { indentation: true, bracketPairs: true },
          fixedOverflowWidgets: true,
        }}
      />
    </div>
  );
}
