// Run: npm --prefix web test   (node --test; Node strips the TS types)
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { actionSuffix, countdown, currentRevisionId, expectFrom, fileSummary, revisionSource, rollbackBlocked, settingsRollbackBlocked, settingsSource, versionSource } from './history.ts'

test('version and revision sources', () => {
  assert.equal(versionSource('upgrade').label, 'Package upgrade')
  assert.equal(settingsSource('save').label, 'Saved')
  assert.equal(settingsSource('api').label, 'API deploy')
  assert.equal(versionSource('external').tone, 'warn')
  assert.equal(versionSource('external').label, 'Changed outside EasyManager')
  assert.equal(versionSource('something-new').label, 'something-new')
  assert.equal(revisionSource('base', true).label, 'Deploy')
  assert.equal(revisionSource('base', false).label, 'Rendering')
  assert.equal(revisionSource('restore', true).label, 'Rollback')
})

test('file summary', () => {
  assert.equal(fileSummary([]), 'no files')
  assert.equal(fileSummary(['a.cfg']), 'a.cfg')
  assert.equal(fileSummary(['a.cfg', 'b.cfg']), 'a.cfg, b.cfg')
  assert.equal(fileSummary(['a.cfg', 'b.cfg', 'c.cfg', 'd.cfg']), 'a.cfg, b.cfg and 2 more')
})

test('current revision skips renderings', () => {
  assert.equal(currentRevisionId([]), undefined)
  assert.equal(
    currentRevisionId([
      { id: 9, restorable: false },
      { id: 8, restorable: true },
      { id: 3, restorable: true },
    ]),
    8,
  )
})

test('rollback needs every explicit choice', () => {
  const base = { files: [{}], external: false }
  assert.equal(rollbackBlocked(base, { overwriteExternal: false }), '')
  assert.match(rollbackBlocked({ ...base, blockers: ['Validation failed: x'] }, { overwriteExternal: true, draft: 'keep' }), /Validation failed/)
  assert.equal(rollbackBlocked({ ...base, files: [] }, { overwriteExternal: false }), 'Nothing to roll back')
  assert.match(rollbackBlocked({ ...base, external: true }, { overwriteExternal: false }), /outside EasyManager/)
  assert.equal(rollbackBlocked({ ...base, external: true }, { overwriteExternal: true }), '')
  assert.match(rollbackBlocked({ ...base, draft_files: ['a.cfg'] }, { overwriteExternal: false }), /draft/)
  assert.equal(rollbackBlocked({ ...base, draft_files: ['a.cfg'] }, { overwriteExternal: false, draft: 'discard' }), '')
})

test('expect map and action suffix', () => {
  assert.deepEqual(expectFrom([{ path: '/etc/a', live_sha: 'x' }, { path: '/etc/b', live_sha: '' }]), { '/etc/a': 'x', '/etc/b': '' })
  assert.equal(actionSuffix('restart'), ' & restart')
  assert.equal(actionSuffix('reload'), ' & reload')
  assert.equal(actionSuffix('none'), '')
})

test('settings history sources', () => {
  assert.equal(settingsSource('save').label, 'Saved')
  assert.equal(settingsSource('live_snapshot').label, 'In force before a change')
  assert.equal(settingsSource('auto_rollback').tone, 'warn')
  assert.equal(settingsSource('new-kind').label, 'new-kind')
})

test('settings rollback gating', () => {
  const ok = { unchanged: false, blockers: [], problems: [], warnings: [], draft_differs: false, missing_secrets: [] }
  assert.equal(settingsRollbackBlocked(ok, false, ''), '')
  assert.match(settingsRollbackBlocked({ ...ok, unchanged: true }, true, 'keep'), /in force/)
  assert.match(settingsRollbackBlocked({ ...ok, missing_secrets: ['x'] }, true, 'keep'), /secrets/)
  assert.equal(settingsRollbackBlocked({ ...ok, blockers: ['busy'] }, true, 'keep'), 'busy')
  assert.match(settingsRollbackBlocked({ ...ok, problems: ['bad'] }, true, 'keep'), /checks/)
  assert.match(settingsRollbackBlocked({ ...ok, warnings: ['risk'] }, false, ''), /Acknowledge/)
  assert.equal(settingsRollbackBlocked({ ...ok, warnings: ['risk'] }, true, ''), '')
  assert.match(settingsRollbackBlocked({ ...ok, draft_differs: true }, false, ''), /draft/)
  assert.equal(settingsRollbackBlocked({ ...ok, draft_differs: true }, false, 'keep'), '')
})

test('countdown', () => {
  assert.equal(countdown(125), '2:05')
  assert.equal(countdown(-3), '0:00')
  assert.equal(countdown(59.7), '0:59')
})
