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
    ['enum Role {', 'Role', 'entity.name.type.table.quartz'],
    ['  UUID id: @id @default(uuid())', 'UUID', 'support.type.quartz'],
    ['  UUID id: @id @default(uuid())', 'uuid', 'support.function.quartz'],
    ['  BigInt views: @default(0)', 'BigInt', 'support.type.quartz'],
    ['  BigInt views: @default(0)', '0', 'constant.numeric.quartz'],
    ['  Decimal price: @default("0.00")', 'Decimal', 'support.type.quartz'],
    ['  Json meta', 'Json', 'support.type.quartz'],
    ['  Bytes avatar', 'Bytes', 'support.type.quartz'],
    ['  DateTime? publishedAt: @default(now())', 'DateTime', 'support.type.quartz'],
    ['  DateTime? publishedAt: @default(now())', 'now', 'support.function.quartz'],
    ['  Boolean active: @default(true)', 'Boolean', 'support.type.quartz'],
    ['  Boolean active: @default(true)', 'true', 'constant.language.boolean.quartz'],
    ['  Int userID: @index @references(User.id, onDelete: Cascade)', '@references', 'storage.modifier.quartz'],
    ['  Int userID: @index @references(User.id, onDelete: Cascade)', 'onDelete', 'variable.other.property.quartz'],
    ['  Int userID: @index @references(User.id, onDelete: Cascade)', 'Cascade', 'constant.language.action.quartz'],
    ['  @@unique(userID, slug)', '@@unique', 'storage.modifier.quartz'],
    ['  String email: @unique @minLen(5) @maxLen(30) @pattern("^[^@]+@[^@]+$")', '@minLen', 'storage.modifier.quartz'],
    ['  String email: @unique @minLen(5) @maxLen(30) @pattern("^[^@]+@[^@]+$")', '@pattern', 'storage.modifier.quartz'],
    ['  Int age: @min(0) @max(150) @nonNegative', '@nonNegative', 'storage.modifier.quartz'],
    ['  Int score: @positive', '@positive', 'storage.modifier.quartz'],
    ['  @@check(endAt > startAt && (discount == null || discount <= price))', '@@check', 'storage.modifier.quartz'],
    ['  @@check(endAt > startAt && (discount == null || discount <= price))', 'null', 'constant.language.null.quartz'],
    ['  @@check(endAt > startAt && (discount == null || discount <= price))', '&&', 'keyword.operator.quartz'],
    ['  @@check(endAt > startAt && (discount == null || discount <= price))', '<=', 'keyword.operator.quartz'],
    ['  Int id: @id @default(autoinc())', 'autoinc', 'support.function.quartz'],
    ['  // String ignored', 'String', 'comment.line.double-slash.quartz'],
    ['  /* comment', 'comment', 'comment.block.quartz'],
    ['     String still ignored */', 'String', 'comment.block.quartz'],
    ['}', '}', 'punctuation.section.braces.quartz'],
    ['databaseUrl: env("DATABASE_URL")', 'databaseUrl', 'variable.other.property.quartz'],
    ['databaseUrl: env("DATABASE_URL")', 'DATABASE_URL', 'string.quoted.double.quartz'],
    ['schema: "quartz/schema.quartz"', 'schema', 'variable.other.property.quartz'],
    ['migrations: "quartz/migrations"', 'migrations', 'variable.other.property.quartz'],
    ['output: "quartzgen/client.go"', 'output', 'variable.other.property.quartz'],
    ['seed: "quartz/seed.sql"', 'seed', 'variable.other.property.quartz'],
    ['  Float scale: @default(1.5e-3)', '1.5e-3', 'constant.numeric.quartz'],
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
