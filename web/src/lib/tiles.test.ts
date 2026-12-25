import test from 'node:test'
import assert from 'node:assert/strict'
import { lastSpan, maxColumns, tileColumns } from './tiles.ts'

test('maxColumns', () => {
  assert.equal(maxColumns(0, 400, 16), 1)
  assert.equal(maxColumns(900, 400, 16), 2)
  assert.equal(maxColumns(1136, 416, 16), 2)
  assert.equal(maxColumns(1648, 330, 16), 4)
})

test('tileColumns prefers full rows', () => {
  assert.equal(tileColumns(16, 4), 4)
  assert.equal(tileColumns(16, 3), 2)
  assert.equal(tileColumns(15, 3), 3)
  assert.equal(tileColumns(14, 3), 2)
  assert.equal(tileColumns(2, 4), 2)
  assert.equal(tileColumns(0, 4), 1)
  assert.equal(tileColumns(9, 1), 1)
})

test('lastSpan fills the last row', () => {
  assert.equal(lastSpan(16, 4), 1)
  assert.equal(lastSpan(14, 3), 2)
  assert.equal(lastSpan(13, 3), 3)
  assert.equal(lastSpan(5, 1), 1)
})
