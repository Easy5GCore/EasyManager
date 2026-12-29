import { test } from "node:test";
import assert from "node:assert/strict";
import { groupSections, pickSection, sectionToneClass, visibleSections, type SectionItem } from "./sectionnav.ts";

const items: SectionItem[] = [
  { id: "host", label: "Host", group: "General" },
  { id: "tls", label: "Certificate", group: "General" },
  { id: "backup", label: "Backups", group: "Data", hidden: true },
  { id: "diag", label: "Diagnostics", group: "Data" },
  { id: "about", label: "About" },
];

test("visible sections drop the hidden ones and keep the order", () => {
  assert.deepEqual(visibleSections(items).map((i) => i.id), ["host", "tls", "diag", "about"]);
});

test("groups are runs under one heading, in the page's order", () => {
  assert.deepEqual(
    groupSections(items).map((g) => [g.group, g.items.map((i) => i.id)]),
    [["General", ["host", "tls"]], ["Data", ["diag"]], ["", ["about"]]],
  );
  const back: SectionItem[] = [{ id: "a", label: "A", group: "X" }, { id: "b", label: "B", group: "Y" }, { id: "c", label: "C", group: "X" }];
  assert.deepEqual(groupSections(back).map((g) => g.group), ["X", "Y", "X"]);
});

test("pick: the wanted section, else the fallback, else the first offered one", () => {
  assert.equal(pickSection(items, "tls"), "tls");
  assert.equal(pickSection(items, "backup", "diag"), "diag", "a hidden section is not offered");
  assert.equal(pickSection(items, "nope", "about"), "about");
  assert.equal(pickSection(items, undefined), "host");
  assert.equal(pickSection(items, "nope", "backup"), "host", "a hidden fallback is not offered either");
  assert.equal(pickSection([{ id: "x", label: "X", hidden: true }], "x"), undefined);
});

test("badge tones map to the theme's text colours", () => {
  assert.equal(sectionToneClass("ok"), "text-ok");
  assert.equal(sectionToneClass("err"), "text-err");
  assert.equal(sectionToneClass(undefined), "text-fg-subtle");
});
