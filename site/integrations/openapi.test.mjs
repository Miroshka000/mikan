// The API reference marks "session only" what no API key reaches, and the panel decides that
// (internal/panel/api/apikeys.go): by an operation's mark x-session-only, which the export
// carries, and by its tags, sessionOnlyTags, which it does not. openapi.mjs keeps a copy of
// those tags; these tests hold it to the panel's list. CI runs them (ci.yml, job panel):
//   node --test site/integrations/openapi.test.mjs
import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { test } from 'node:test';
import { derive, sessionOnlyTags } from './openapi.mjs';

const api = new URL('../../internal/panel/api/', import.meta.url);

/** The source of the panel's API package, its tests left out. */
function panelSource() {
	return readdirSync(api)
		.filter((name) => name.endsWith('.go') && !name.endsWith('_test.go'))
		.map((name) => readFileSync(new URL(name, api), 'utf8'))
		.join('\n');
}

/**
 * The panel's sessionOnlyTags: each item a string, or a string constant of the package.
 * @param {string} go
 */
function panelSessionOnlyTags(go) {
	const list = go.match(/\bsessionOnlyTags\s*=\s*\[\]string\{([^}]*)\}/)?.[1];
	assert.ok(list !== undefined, 'no sessionOnlyTags = []string{...} in internal/panel/api');
	return list
		.split(',')
		.map((item) => item.trim())
		.filter(Boolean)
		.map((item) => {
			const literal = item.match(/^"([^"\\]*)"$/);
			if (literal) return literal[1];
			assert.match(item, /^\w+$/, `${item} in sessionOnlyTags is neither a string nor a constant`);
			const constant = go.match(new RegExp(`\\b${item}\\s*=\\s*"([^"\\\\]*)"`));
			assert.ok(constant, `${item} in sessionOnlyTags is not a string constant of internal/panel/api`);
			return constant[1];
		});
}

test("the docs' session-only tags are the panel's", () => {
	assert.deepEqual([...sessionOnlyTags].sort(), panelSessionOnlyTags(panelSource()).sort());
});

test('an operation is session only by its mark or by any of its tags', () => {
	const op = (/** @type {string[]} */ tags, extra = {}) => ({ tags, summary: 's', responses: {}, ...extra });
	const spec = {
		info: { title: 'mikan', version: 'dev' },
		paths: {
			'/a': {
				get: op(['users']),
				post: op(['users', sessionOnlyTags[0]]),
				put: op(['users'], { 'x-session-only': true }),
				delete: op([sessionOnlyTags[0]], { security: [{}] }),
			},
		},
	};
	const ops = derive(spec, 'en', '1.0.0', '').paths['/a'];
	assert.equal(ops.get.security, undefined, 'any key reads');
	assert.deepEqual(ops.post.security, [{ session: [] }], 'a session-only tag that is not the first');
	assert.deepEqual(ops.put.security, [{ session: [] }], 'the mark');
	assert.deepEqual(ops.delete.security, [], 'public: open without a key');
});
