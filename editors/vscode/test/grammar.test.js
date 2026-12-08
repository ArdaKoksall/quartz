const assert = require('node:assert/strict');
const { readFile } = require('node:fs/promises');
const path = require('node:path');
const test = require('node:test');
const oniguruma = require('vscode-oniguruma');
const textmate = require('vscode-textmate');

const extensionPath = path.join(__dirname, '..');
const manifest = require('../package.json');

test('highlights Quartz schema, config, migration metadata, and comments', async () => {
  const wasm = await readFile(require.resolve('vscode-oniguruma/release/onig.wasm'));
  await oniguruma.loadWASM(wasm.buffer.slice(wasm.byteOffset, wasm.byteOffset + wasm.byteLength));
  const contribution = manifest.contributes.grammars[0];
  const grammarPath = path.join(extensionPath, contribution.path);
  const registry = new textmate.Registry({
    onigLib: Promise.resolve(oniguruma),
    loadGrammar: async () => textmate.parseRawGrammar(await readFile(grammarPath, 'utf8'), grammarPath),
  });
  const grammar = await registry.loadGrammar(contribution.scopeName);
  assert.ok(grammar);
  let state = textmate.INITIAL;
  for (const [line, text, scope] of [
    ['table Équipe {', 'Équipe', 'entity.name.type.table.quartz'],
    ['  DateTime? publishedAt', 'DateTime', 'support.type.quartz'],
    ['  Boolean active', 'Boolean', 'support.type.quartz'],
    ['  Int userID: @references(User.id)', '@references', 'storage.modifier.quartz'],
    ['  Int id: @id @default(autoinc())', 'autoinc', 'support.function.quartz'],
    ['  // String ignored', 'String', 'comment.line.double-slash.quartz'],
    ['  /* comment', 'comment', 'comment.block.quartz'],
    ['     String still ignored */', 'String', 'comment.block.quartz'],
    ['}', '}', 'punctuation.section.braces.quartz'],
    ['databaseUrl: env("DATABASE_URL")', 'databaseUrl', 'variable.other.property.quartz'],
    ['databaseUrl: env("DATABASE_URL")', 'DATABASE_URL', 'string.quoted.double.quartz'],
    ['createdBy: "Someone"', 'createdBy', 'variable.other.property.quartz'],
  ]) {
    const result = grammar.tokenizeLine(line, state);
    state = result.ruleStack;
    const index = line.indexOf(text);
    const token = result.tokens.find(token => token.startIndex <= index && token.endIndex > index);
    assert.ok(token?.scopes.includes(scope), `Expected ${scope} for ${text} in ${line}`);
  }
  registry.dispose();
});
