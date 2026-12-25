// Run: npm --prefix web test. How DiffViewer (components/monaco/editors.tsx)
// lets go of its models. The fakes behave like Monaco's DiffEditorWidget: it
// watches the models it shows, and a model disposed while still shown raises
// "TextModel got disposed before DiffEditorWidget model got reset".
import { test } from "node:test";
import assert from "node:assert/strict";
import { diffModelPaths, releaseDiffModels } from "./diffmodels.ts";

const BUG = "TextModel got disposed before DiffEditorWidget model got reset";

class FakeModel {
  disposed = false;
  private watchers = new Set<() => void>();
  isDisposed() {
    return this.disposed;
  }
  onWillDispose(fn: () => void) {
    this.watchers.add(fn);
    return () => this.watchers.delete(fn);
  }
  dispose() {
    if (this.disposed) return;
    for (const fn of [...this.watchers]) fn();
    this.disposed = true;
  }
}

class FakeDiffEditor {
  disposed = false;
  model: { original: FakeModel; modified: FakeModel } | null = null;
  private unwatch: (() => void)[] = [];
  private errors: string[];
  constructor(errors: string[]) {
    this.errors = errors;
  }
  setModel(m: { original: FakeModel; modified: FakeModel } | null) {
    if (this.disposed) throw new Error("editor disposed");
    this.unwatch.forEach((u) => u());
    this.unwatch = [];
    this.model = m;
    if (m)
      for (const t of [m.original, m.modified])
        this.unwatch.push(t.onWillDispose(() => this.errors.push(BUG)));
  }
  getModel() {
    return this.model;
  }
  dispose() {
    this.unwatch.forEach((u) => u());
    this.unwatch = [];
    this.disposed = true;
  }
}

/** A viewer's setup: an editor showing its two models, and a task queue. */
function setup() {
  const errors: string[] = [];
  const original = new FakeModel();
  const modified = new FakeModel();
  const editor = new FakeDiffEditor(errors);
  editor.setModel({ original, modified });
  const queue: (() => void)[] = [];
  const later = (fn: () => void) => void queue.push(fn);
  const flush = () => queue.splice(0).forEach((fn) => fn());
  // What @monaco-editor/react's DiffEditor does on unmount with
  // keepCurrentOriginalModel and keepCurrentModifiedModel.
  const libraryCleanup = () => editor.dispose();
  return { errors, original, modified, editor, later, flush, libraryCleanup };
}

test("the fake reproduces Monaco's error: disposing models the editor still shows", () => {
  const s = setup();
  // @monaco-editor/react's own cleanup without keepCurrent*Model.
  s.original.dispose();
  s.modified.dispose();
  s.editor.dispose();
  assert.deepEqual(s.errors, [BUG, BUG]);
});

test("viewer cleanup first (React's order for a removed tree): reset, then dispose", () => {
  const s = setup();
  releaseDiffModels(s.editor, [s.original, s.modified], s.later);
  assert.equal(s.editor.getModel(), null, "detached at once");
  s.libraryCleanup();
  s.flush();
  assert.deepEqual(s.errors, []);
  assert.ok(s.original.disposed && s.modified.disposed);
});

test("library cleanup first: the editor is gone, the models still go", () => {
  const s = setup();
  s.libraryCleanup();
  releaseDiffModels(s.editor, [s.original, s.modified], s.later);
  s.flush();
  assert.deepEqual(s.errors, []);
  assert.ok(s.original.disposed && s.modified.disposed);
});

test("removed before onMount handed over the editor: disposed after the editor, not leaked", () => {
  const s = setup();
  // The viewer has no editor, but finds its models by their URIs.
  releaseDiffModels(null, [s.original, s.modified], s.later);
  assert.equal(s.original.disposed, false, "still shown: not disposed yet");
  s.libraryCleanup();
  s.flush();
  assert.deepEqual(s.errors, []);
  assert.ok(s.original.disposed && s.modified.disposed);
});

test("StrictMode's early cleanup, before Monaco made anything, does nothing", () => {
  const queue: (() => void)[] = [];
  releaseDiffModels(null, [null, undefined], (fn) => void queue.push(fn));
  assert.equal(queue.length, 0);
});

test("a second cleanup is harmless", () => {
  const s = setup();
  releaseDiffModels(s.editor, [s.original, s.modified], s.later);
  s.libraryCleanup();
  releaseDiffModels(s.editor, [s.original, s.modified], s.later);
  s.flush();
  assert.deepEqual(s.errors, []);
});

test("each viewer owns distinct model URIs", () => {
  const a = diffModelPaths(1);
  const b = diffModelPaths(2);
  assert.notEqual(a.original, a.modified);
  assert.notEqual(a.original, b.original);
  assert.match(a.original, /^inmemory:\/\/easymanager-diff\/1\/original$/);
});
