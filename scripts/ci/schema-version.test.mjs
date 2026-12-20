import assert from 'node:assert/strict';
import test from 'node:test';
import { readComposeSchemaVersion, readEnvSchemaVersion, validateCompatibilityRange } from './schema-version.mjs';

test('parses only the deployment schema fields', () => {
  assert.equal(readEnvSchemaVersion('OTHER=000999\nEDUGRADE_SCHEMA_VERSION=000117\n'), '000117');
  assert.equal(readComposeSchemaVersion('OTHER: 000999\nSCHEMA_VERSION: ${EDUGRADE_SCHEMA_VERSION:-000117}\n'), '000117');
});

test('rejects missing or malformed schema fields', () => {
  assert.equal(readEnvSchemaVersion('EDUGRADE_SCHEMA_VERSION=117\n'), undefined);
  assert.equal(readComposeSchemaVersion('SCHEMA_VERSION: 000117\n'), undefined);
});

test('requires a reviewed range ending at the latest migration', () => {
  const versions = ['000237', '000238', '000239'];
  const compatible = { minimum: '000237', maximum: '000239' };
  assert.deepEqual(validateCompatibilityRange(compatible, versions), compatible);
  assert.throws(() => validateCompatibilityRange(compatible, [...versions, '000240']), /Review the compatibility range/);
  assert.throws(() => validateCompatibilityRange({ ...compatible, minimum: '000236' }, versions), /Review the compatibility range/);
  assert.throws(() => validateCompatibilityRange({ ...compatible, minimum: '000240' }, versions), /Review the compatibility range/);
});
