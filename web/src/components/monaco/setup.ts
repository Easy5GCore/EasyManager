// Monaco is bundled locally (the UI's CSP allows no CDNs). This module wires
// the workers (env.ts) and the EasyManager themes (themes.ts). Import it once
// before rendering an editor: the API reference's JSON editor and the
// settings history's diff viewer.
import "./env";
import * as monaco from "monaco-editor";
import { loader } from "@monaco-editor/react";
import "./themes";
import "./languages";

loader.config({ monaco });

export { monaco };
