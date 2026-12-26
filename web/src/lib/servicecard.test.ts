import test from 'node:test'
import assert from 'node:assert/strict'
import { hintLine, hintTone, serviceNumber, servicePath, serviceSummary, serviceTip, serviceTone, serviceWord, type ServiceFeatureLike } from './servicecard.ts'

const f = (o: Partial<ServiceFeatureLike>): ServiceFeatureLike => ({ key: '4g', label: '4G', state: 'ok', unit: 'UEs', hints: [], note: '', radios: [], ...o })

test('state to tone and word', () => {
  assert.equal(serviceTone('ok'), 'ok')
  assert.equal(serviceTone('degraded'), 'warn')
  assert.equal(serviceTone('down'), 'err')
  assert.equal(serviceTone('unknown'), 'neutral')
  assert.equal(serviceTone('whatever'), 'neutral')
  assert.equal(serviceWord('ok'), 'Up')
  assert.equal(serviceWord('degraded'), 'Degraded')
  assert.equal(serviceWord('down'), 'Down')
  assert.equal(serviceWord('unknown'), 'Unknown')
})

test('the number is never made up', () => {
  assert.equal(serviceNumber(f({ value: 12 })), '12')
  assert.equal(serviceNumber(f({ value: 0 })), '0')
  assert.equal(serviceNumber(f({ value: 12345 })), '12,345')
  assert.equal(serviceNumber(f({ value: null })), '-')
  assert.equal(serviceNumber(f({})), '-')
})

test('tiles open the product pages inside the console', () => {
  assert.equal(servicePath('4g'), '/c/core/ran')
  assert.equal(servicePath('5g'), '/c/core/ran')
  assert.equal(servicePath('data'), '/c/core/dnn')
  assert.equal(servicePath('volte'), '/c/ims/subscribers')
  assert.equal(servicePath('vonr'), '/c/ims/subscribers')
  assert.equal(servicePath('vowifi'), '/c/ims/wifi')
  assert.equal(servicePath('sms'), '/c/ims/sms')
})

test('hint lines read Label: Value', () => {
  assert.equal(hintLine({ label: 'eNBs', value: '2', tone: 'ok' }), 'eNBs: 2')
  assert.equal(hintLine({ label: '', value: 'Up', tone: 'ok' }), 'Up')
  assert.equal(hintTone('err'), 'err')
  assert.equal(hintTone('info'), 'neutral')
})

test('summary: worst state wins, unknown is not good news', () => {
  assert.deepEqual(
    (({ tone, text }) => ({ tone, text }))(serviceSummary([f({}), f({ state: 'ok' })])),
    { tone: 'ok', text: 'All Up' },
  )
  assert.equal(serviceSummary([f({}), f({ state: 'degraded' })]).tone, 'warn')
  assert.equal(serviceSummary([f({ state: 'degraded' }), f({ state: 'down' })]).text, 'Down: 1')
  assert.equal(serviceSummary([f({ state: 'unknown' })]).tone, 'neutral')
  assert.equal(serviceSummary([f({}), f({ state: 'unknown' })]).text, 'All Reported Up (Unknown: 1)')
  assert.equal(serviceSummary([]).text, 'Nothing Reported')
})

test('tip explains the number, radios and note', () => {
  assert.equal(serviceTip(f({ radios: ['enb-1', 'enb-2'], note: 'No eNBs is connected' })), 'The number counts ues. Radios: enb-1, enb-2. No eNBs is connected.')
  assert.equal(serviceTip(f({ unit: '', radios: null })), 'Reported by the product.')
})

import { serviceAge, serviceStale, serviceUpdated } from './servicecard.ts'

test('age, staleness and the updated line', () => {
  const now = Date.parse('2026-12-26T10:00:30Z')
  assert.equal(serviceAge('2026-12-26T10:00:00Z', now), 30)
  assert.equal(serviceAge('2026-12-26T10:01:00Z', now), 0)
  assert.equal(serviceAge(undefined, now), 0)
  assert.equal(serviceAge('nonsense', now), 0)
  assert.equal(serviceStale(30, 10), false)
  assert.equal(serviceStale(31, 10), true)
  assert.equal(serviceStale(999, 0), false)
  assert.equal(serviceUpdated(4), 'Updated: 4 s Ago')
  assert.equal(serviceUpdated(180), 'Updated: 3 min Ago')
})
