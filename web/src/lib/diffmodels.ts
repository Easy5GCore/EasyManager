// Letting go of a Monaco diff viewer's models. Kept free of Monaco imports so
// the order can be tested without a browser (diffmodels.test.ts).

/** The parts of a Monaco text model this needs. */
export interface DiffModel {
  isDisposed(): boolean;
  dispose(): void;
}

/** The part of a Monaco diff editor this needs. */
export interface DiffEditorHandle {
  setModel(model: null): void;
}

/** The two model URIs a diff viewer owns: unique per viewer, never shared. */
export function diffModelPaths(n: number): { original: string; modified: string } {
  return {
    original: `inmemory://easymanager-diff/${n}/original`,
    modified: `inmemory://easymanager-diff/${n}/modified`,
  };
}

/**
 * releaseDiffModels disposes a diff viewer's own two models without Monaco's
 * "TextModel got disposed before DiffEditorWidget model got reset". A model
 * may only be disposed once no diff editor shows it, so:
 *
 * - it detaches them from the editor first, when the viewer has the editor;
 * - it disposes them later (after the current commit), when
 *   @monaco-editor/react has disposed the editor as well. That covers a
 *   viewer removed before the editor was handed to it (onMount), and holds
 *   whichever order React runs the two components' cleanups in.
 *
 * The models must be looked up now, not later: a remounted viewer (React
 * StrictMode) could otherwise lose models it has just made.
 */
export function releaseDiffModels(
  editor: DiffEditorHandle | null | undefined,
  models: (DiffModel | null | undefined)[],
  later: (fn: () => void) => void = (fn) => void setTimeout(fn, 0),
): void {
  try {
    editor?.setModel(null);
  } catch {
    // Already disposed: it no longer watches the models.
  }
  const own = models.filter((m): m is DiffModel => !!m && !m.isDisposed());
  if (!own.length) return;
  later(() => {
    for (const m of own) if (!m.isDisposed()) m.dispose();
  });
}
