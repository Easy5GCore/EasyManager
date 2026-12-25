import { useEffect, useMemo } from "react";
import Editor from "@monaco-editor/react";
import "@/components/monaco/setup";
import { monaco } from "@/components/monaco/setup";
// The slim Monaco build doesn't re-export the JSON language's defaults.
import * as jsonContribution from "monaco-editor/esm/vs/language/json/monaco.contribution.js";
import { Spinner } from "@/components/ui";
import { useTheme } from "@/lib/theme";
import type { Schema, Spec } from "@/lib/apidocs/types";

const { jsonDefaults } = jsonContribution as unknown as typeof monaco.json;
const SCHEMA_URI = "https://easymanager.invalid/apidocs/";

/**
 * JsonEditor edits a request body with diagnostics from the operation's
 * JSON schema (the spec's components are embedded so $refs resolve).
 */
export function JsonEditor({
  id,
  value,
  onChange,
  schema,
  spec,
  height = 260,
}: {
  id: string;
  value: string;
  onChange: (v: string) => void;
  schema?: Schema;
  spec: Spec;
  height?: number;
}) {
  const [theme] = useTheme();
  const path = `inmemory://easymanager-apidocs/${encodeURIComponent(id)}.json`;
  const full = useMemo(
    () => (schema ? { ...schema, components: { schemas: spec.components?.schemas ?? {} } } : undefined),
    [schema, spec],
  );

  useEffect(() => {
    if (!full) return;
    const uri = `${SCHEMA_URI}${encodeURIComponent(id)}.schema.json`;
    const model = monaco.Uri.parse(path).toString();
    const cur = jsonDefaults.diagnosticsOptions;
    jsonDefaults.setDiagnosticsOptions({
      ...cur,
      validate: true,
      enableSchemaRequest: false,
      schemas: [...(cur.schemas ?? []).filter((s) => s.uri !== uri), { uri, fileMatch: [model], schema: full }],
    });
    return () => {
      const now = jsonDefaults.diagnosticsOptions;
      jsonDefaults.setDiagnosticsOptions({ ...now, schemas: (now.schemas ?? []).filter((s) => s.uri !== uri) });
    };
  }, [full, id, path]);

  return (
    <div className="overflow-hidden rounded-md border border-line">
      <Editor
        height={height}
        language="json"
        path={path}
        value={value}
        onChange={(v) => onChange(v ?? "")}
        theme={theme === "dark" ? "easymanager-dark" : "easymanager-light"}
        loading={<Spinner />}
        options={{
          fontFamily: "ui-monospace, SFMono-Regular, 'Cascadia Mono', 'Segoe UI Mono', Menlo, Consolas, monospace",
          fontSize: 12.5,
          lineHeight: 19,
          tabSize: 2,
          minimap: { enabled: false },
          scrollBeyondLastLine: false,
          automaticLayout: true,
          wordWrap: "on",
          fixedOverflowWidgets: true,
          padding: { top: 6, bottom: 6 },
          lineNumbersMinChars: 3,
          folding: true,
          renderLineHighlight: "none",
          scrollbar: { alwaysConsumeMouseWheel: false },
        }}
      />
    </div>
  );
}
