// Run: npm --prefix web test   (node --test; Node strips the TS types)
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { exampleFromSchema, exampleForParameter } from "./generate.ts";
import { schemaTree, secretFields, type TreeNode } from "./schema.ts";
import { curlCommand, fetchSnippet, fillPath, pyLiteral, pythonSnippet, queryString, shellQuote } from "./snippets.ts";
import { MASK, isSecretSchema, maskHeaders, maskJSONText, maskSecrets } from "./secrets.ts";
import { groupByTag, listOperations, normalize, searchOps } from "./spec.ts";
import { CURATED, deepMerge, operationExamples } from "./examples.ts";
import type { Spec } from "./types.ts";

const spec: Spec = {
  openapi: "3.1.0",
  info: { title: "t", version: "1" },
  paths: {
    "/things/{id}": {
      get: { operationId: "getThing", tags: ["things"], "x-permission": "things.read", responses: { "200": { description: "OK", content: { "application/json": { schema: { $ref: "#/components/schemas/Thing" } } } } } },
      delete: { operationId: "deleteThing", tags: ["things"], "x-permission": "things.write things.admin", responses: { "204": { description: "No Content" } } },
      parameters: [],
    },
    "/login": { post: { operationId: "login", tags: ["auth"], "x-public": true, responses: {} } },
  },
  components: {
    schemas: {
      Base: { type: "object", required: ["id"], properties: { id: { type: "integer", format: "int64", minimum: 1 }, created_at: { type: "string", format: "date-time", readOnly: true } } },
      Thing: {
        allOf: [{ $ref: "#/components/schemas/Base" }],
        type: "object",
        required: ["serial", "kind"],
        properties: {
          $schema: { type: "string", readOnly: true, examples: ["/api/v1/schemas/Thing.json"] },
          serial: { type: "string", pattern: "^[0-9]{10}$" },
          kind: { type: "string", enum: ["a", "b"] },
          note: { type: ["string", "null"], description: "Free text" },
          parent: { $ref: "#/components/schemas/Thing" },
          tags: { type: "array", items: { $ref: "#/components/schemas/Tag" } },
          labels: { type: "object", additionalProperties: { type: "string" } },
          password: { type: "string", description: "Write-only; stored encrypted", writeOnly: true },
          secret: { type: "boolean" },
          shape: { oneOf: [{ $ref: "#/components/schemas/Tag" }, { type: "integer" }] },
          maybe: { anyOf: [{ $ref: "#/components/schemas/Tag" }, { type: "null" }] },
          port: { type: "integer", minimum: 1024, maximum: 2000 },
          retries: { type: "integer", default: 3 },
          vendor: { type: "string", examples: ["Acme"] },
        },
      },
      Tag: { type: "object", required: ["name"], properties: { name: { type: "string" }, color: { type: "string", nullable: true } } },
    },
  },
};

const find = (n: TreeNode, name: string) => n.children.find((c) => c.name === name);

test("normalize: $ref, allOf merge and nullability", () => {
  const n = normalize(spec, { $ref: "#/components/schemas/Thing" });
  assert.equal(n.ref, "Thing");
  assert.deepEqual(n.types, ["object"]);
  assert.ok(n.schema.properties?.id, "allOf member's properties merged");
  assert.deepEqual(new Set(n.schema.required), new Set(["id", "serial", "kind"]));
  assert.equal(normalize(spec, { type: ["string", "null"] }).nullable, true);
  assert.equal(normalize(spec, { type: "string", nullable: true }).nullable, true);
  const m = normalize(spec, { anyOf: [{ $ref: "#/components/schemas/Tag" }, { type: "null" }] });
  assert.equal(m.nullable, true);
  assert.equal(m.ref, "Tag");
});

test("schemaTree: properties, refs, arrays, maps, variants, cycles", () => {
  const t = schemaTree(spec, { $ref: "#/components/schemas/Thing" }, { mode: "request" });
  assert.equal(t.type, "Thing");
  assert.equal(find(t, "$schema"), undefined, "huma's $schema link is hidden");
  assert.equal(find(t, "created_at"), undefined, "readOnly hidden in requests");
  assert.equal(find(t, "serial")?.required, true);
  assert.ok(find(t, "serial")?.constraints.includes("pattern ^[0-9]{10}$"));
  assert.deepEqual(find(t, "kind")?.enum, ["a", "b"]);
  const note = find(t, "note")!;
  assert.equal(note.nullable, true);
  assert.equal(note.type, "string");
  const parent = find(t, "parent")!;
  assert.equal(parent.circular, true);
  assert.match(parent.type, /recursive/);
  const tags = find(t, "tags")!;
  assert.equal(tags.type, "array of Tag");
  assert.deepEqual(tags.children.map((c) => c.name), ["name", "color"]);
  assert.equal(tags.children[1].nullable, true);
  assert.equal(find(t, "labels")?.type, "map of string");
  const shape = find(t, "shape")!;
  assert.deepEqual(shape.variants?.map((v) => v.label), ["Tag", "integer (int64)".replace(" (int64)", "")]);
  const maybe = find(t, "maybe")!;
  assert.equal(maybe.nullable, true);
  assert.equal(maybe.refName, "Tag");
  assert.equal(find(t, "port")?.constraints.join(" "), "≥ 1024 ≤ 2000");
  assert.equal(find(t, "retries")?.hasDefault, true);
  // Response mode: readOnly shown, writeOnly hidden.
  const r = schemaTree(spec, { $ref: "#/components/schemas/Thing" }, { mode: "response" });
  assert.ok(find(r, "created_at"));
  assert.equal(find(r, "password"), undefined);
});

test("secret markers", () => {
  const t = schemaTree(spec, { $ref: "#/components/schemas/Thing" }, { mode: "request" });
  assert.equal(find(t, "password")?.secret, true);
  assert.equal(find(t, "secret")?.secret, false, "boolean flags are not secrets");
  assert.equal(find(t, "serial")?.secret, false);
  assert.equal(isSecretSchema("totp_secret", { type: "string" }, ["string"]), true);
  assert.equal(isSecretSchema("has_password", { type: "boolean" }, ["boolean"]), false);
  assert.equal(isSecretSchema("key", { type: "string" }, ["string"]), false);
  assert.equal(isSecretSchema("pw", { type: "string", description: "Write-only; stored encrypted" }, ["string"]), true);
  assert.ok(secretFields(spec, { $ref: "#/components/schemas/Thing" }).has("password"));
});

test("examples from schemas", () => {
  const req = exampleFromSchema(spec, { $ref: "#/components/schemas/Thing" }, { mode: "request" }) as Record<string, unknown>;
  assert.equal(req.serial, "1234567890");
  assert.match(req.serial as string, /^[0-9]{10}$/);
  assert.equal(req.kind, "a");
  assert.equal(req.$schema, undefined);
  assert.equal(req.created_at, undefined, "readOnly not in requests");
  assert.equal(typeof req.password, "string", "writeOnly in requests");
  assert.equal(req.port, 1024, "53 bounded by minimum");
  assert.equal(req.retries, 3, "default used");
  assert.equal(req.vendor, "Acme", "spec example used");
  assert.ok((req.id as number) >= 1);
  assert.deepEqual(req.parent, {}, "cycles stop");
  assert.deepEqual(req.tags, [{ name: "example", color: "example" }]);
  assert.deepEqual(req.labels, { key: "example" });
  assert.deepEqual(req.shape, { name: "example", color: "example" });
  const res = exampleFromSchema(spec, { $ref: "#/components/schemas/Thing" }, { mode: "response" }) as Record<string, unknown>;
  assert.equal(res.password, undefined, "writeOnly not in responses");
  assert.equal(res.created_at, "2026-01-15T09:30:00Z");
  const reqOnly = exampleFromSchema(spec, { $ref: "#/components/schemas/Thing" }, { mode: "request", requiredOnly: true }) as Record<string, unknown>;
  assert.deepEqual(Object.keys(reqOnly).sort(), ["id", "kind", "serial"]);
  assert.equal(exampleFromSchema(spec, { type: "string", pattern: "^[0-9a-f]{32}$" }, { mode: "request", name: "x" }), "123456789abcdef0123456789abcdef0");
  assert.equal(exampleFromSchema(spec, { type: "string" }, { mode: "request", name: "peer_ip" }), "192.0.2.10");
  assert.equal(exampleFromSchema(spec, { type: "string" }, { mode: "request", name: "hostname" }), "manager.example.net");
  assert.equal(exampleFromSchema(spec, { type: "string", maxLength: 3 }, { mode: "request", name: "x" }), "exa");
  assert.equal(exampleForParameter(spec, { name: "unit", in: "path", schema: { type: "string" } }), "easymanager-api.service");
});

test("operations, groups and search", () => {
  const ops = listOperations(spec);
  assert.equal(ops.length, 3);
  const del = ops.find((o) => o.id === "deleteThing")!;
  assert.deepEqual(del.permissions, ["things.write", "things.admin"]);
  assert.equal(ops.find((o) => o.id === "login")!.public, true);
  assert.deepEqual(groupByTag(ops).map((g) => g.tag), ["auth", "things"]);
  assert.deepEqual(searchOps(ops, "delete things").map((o) => o.id), ["deleteThing"]);
  assert.deepEqual(searchOps(ops, "GET /things").map((o) => o.id), ["getThing"]);
});

test("curl, Python and fetch samples", () => {
  assert.equal(fillPath("/secrets/{name}", { name: "a b/c" }), "/secrets/a%20b%2Fc");
  assert.equal(fillPath("/jobs/{id}", {}), "/jobs/{id}");
  assert.equal(queryString([["q", "a b"], ["limit", ""], ["offset", "0"]]), "?q=a+b&offset=0");
  assert.equal(shellQuote("it's"), `'it'\\''s'`);
  const base = "https://manager.example.net/api/v1";
  const get = curlCommand({ method: "GET", base, path: "/jobs/{id}", pathParams: { id: 42 } });
  assert.equal(get, `curl -sS https://manager.example.net/api/v1/jobs/42 \\\n  -H "Authorization: Bearer $EASYMANAGER_TOKEN"`);
  const post = curlCommand({ method: "POST", base, path: "/network/check", query: [["dry", "1"]], body: { number: "O'Brien" } });
  assert.match(post, /^curl -sS -X POST 'https:\/\/manager\.example\.net\/api\/v1\/network\/check\?dry=1'/);
  assert.ok(post.includes(`-H 'Content-Type: application/json'`));
  assert.ok(post.includes(`--data-raw '{\n  "number": "O'\\''Brien"\n}'`));
  const pub = curlCommand({ method: "POST", base, path: "/auth/login", body: {}, noAuth: true });
  assert.ok(!pub.includes("Authorization"));
  assert.equal(pyLiteral({ a: true, b: null, c: [1, "x"] }), `{\n    "a": True,\n    "b": None,\n    "c": [1, "x"],\n}`);
  const py = pythonSnippet({ method: "DELETE", base, path: "/service-accounts/{id}", pathParams: { id: 7 } });
  assert.ok(py.includes(`requests.delete(\n    "https://manager.example.net/api/v1/service-accounts/7"`));
  assert.ok(py.includes(`os.environ["EASYMANAGER_TOKEN"]`));
  const raw = pythonSnippet({ method: "POST", base, path: "/x", rawBody: "{bad" });
  assert.equal(raw.match(/headers=/g)?.length, 1);
  const js = fetchSnippet({ method: "PUT", base, path: "/logs/settings", body: { max_messages: 1 } });
  assert.ok(js.includes(`method: "PUT"`) && js.includes("JSON.stringify("));
});

test("secret masking", () => {
  const v = {
    username: "operator",
    password: "hunter2",
    me: { csrf_token: "abc", permissions: ["x"] },
    keys: [{ private_key: "00", passphrase: "", key_id: "8000" }],
    created: { id: 7, token: "emgr_abcdefgh12345678" },
    note: "emgr_abcdefgh12345678",
    secret: true,
    has_password: true,
    target: { auth_password: "p", host_key: "ssh-ed25519 AAAA" },
  };
  const m = maskSecrets(v) as typeof v;
  assert.equal(m.username, "operator");
  assert.equal(m.password, MASK);
  assert.equal(m.me.csrf_token, MASK);
  assert.deepEqual(m.me.permissions, ["x"]);
  assert.equal(m.keys[0].private_key, MASK);
  assert.equal(m.keys[0].passphrase, "", "empty stays empty");
  assert.equal(m.keys[0].key_id, "8000");
  assert.equal(m.created.token, MASK);
  assert.equal(m.note, MASK, "API tokens are masked under any key");
  assert.equal(m.secret, true);
  assert.equal(m.has_password, true);
  assert.equal(m.target.auth_password, MASK);
  assert.equal(m.target.host_key, "ssh-ed25519 AAAA");
  assert.equal(v.password, "hunter2", "input untouched");
  assert.equal((maskSecrets({ backup_pw: "x" }, new Set(["backup_pw"])) as { backup_pw: string }).backup_pw, MASK);
  const t = maskJSONText(`{"token":"emgr_abcdefgh12345678"}`);
  assert.equal(t.masked, true);
  assert.ok(!t.text.includes("emgr_abcdefgh"));
  assert.deepEqual(maskJSONText("not json"), { text: "not json", masked: false });
  assert.deepEqual(maskHeaders([["Authorization", "Bearer emgr_x"], ["X-CSRF-Token", "t"], ["Content-Type", "application/json"]]), [
    ["Authorization", `Bearer ${MASK}`],
    ["X-CSRF-Token", MASK],
    ["Content-Type", "application/json"],
  ]);
});

test("deepMerge", () => {
  assert.deepEqual(deepMerge({ a: { b: 1, c: 2 }, d: [1] }, { a: { b: 3 }, d: [2] }), { a: { b: 3, c: 2 }, d: [2] });
  assert.equal(deepMerge(1, undefined), 1);
});

test("the API's own document: every operation documents and generates", () => {
  const real = JSON.parse(readFileSync(new URL("../../../../api/openapi.json", import.meta.url), "utf8")) as Spec;
  const ops = listOperations(real);
  assert.ok(ops.length > 50);
  for (const o of ops) {
    assert.ok(o.public || o.op["x-permission"] !== undefined, `${o.id} carries x-permission or x-public`);
    const ex = operationExamples(real, o);
    for (const name of Object.keys(ex.pathParams)) assert.ok(ex.pathParams[name] !== "", `${o.id} ${name}`);
    if (o.op.requestBody) assert.notEqual(ex.request, undefined, `${o.id} has a request example`);
    schemaTree(real, o.op.requestBody?.content?.["application/json"]?.schema, { mode: "request" });
  }
  for (const id of Object.keys(CURATED)) assert.ok(ops.some((o) => o.id === id), `curated ${id} is a real operation`);
  const adopt = operationExamples(real, ops.find((o) => o.id === "adoptCluster")!);
  assert.equal((adopt.request as { core_url: string }).core_url, "https://192.0.2.10:8443");
});
