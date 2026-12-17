const assert = require('node:assert/strict');
const fs = require('node:fs/promises');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

async function loadExtension(trusted) {
  const uri = value => ({ path: value, fsPath: value, toString: () => value });
  const folder = { uri: uri('/repo') };
  const commands = new Map();
  const tasks = [];
  const warnings = [];
  const vscode = {
    FileType: { File: 1 },
    Uri: { joinPath: (base, name) => uri(path.posix.join(base.path, name)) },
    window: {
      activeTextEditor: { document: { uri: uri('/repo/example/quartz/schema.quartz') } },
      showWarningMessage: message => warnings.push(message),
    },
    workspace: {
      isTrusted: trusted,
      workspaceFolders: [folder],
      getWorkspaceFolder: target => /^\/repo(?:\/|$)/.test(target.path) ? { ...folder } : undefined,
      fs: {
        async stat(target) {
          if (target.path === '/repo/example/config.quartz') return { type: 1 };
          throw Object.assign(new Error('File not found'), { code: 'FileNotFound' });
        },
      },
    },
    commands: { registerCommand: (id, command) => commands.set(id, command) },
    tasks: { executeTask: task => tasks.push(task) },
    ProcessExecution: function (executable, args, options) {
      Object.assign(this, { executable, args, options });
    },
    Task: function (definition, scope, label, source, execution) {
      Object.assign(this, { definition, scope, label, source, execution });
    },
  };
  const source = await fs.readFile(path.join(__dirname, '../extension.js'), 'utf8');
  const module = { exports: {} };
  vm.runInNewContext(source, {
    module,
    require: name => {
      assert.equal(name, 'vscode');
      return vscode;
    },
  });
  module.exports.activate({ subscriptions: [] });
  return { commands, tasks, warnings };
}

test('commands use the closest workspace configuration and run the Quartz executable', async () => {
  const { commands, tasks } = await loadExtension(true);
  for (const command of ['validate', 'fmt', 'generate', 'doctor', 'migrateStatus', 'migrateApply', 'migrateDiff', 'panel']) {
    await commands.get(`quartz.${command}`)();
  }
  assert.equal(tasks.length, 8);
  assert.equal(tasks[0].execution.executable, 'quartz');
  assert.equal(tasks[0].execution.options.cwd, '/repo/example');
  assert.deepEqual(tasks.map(task => [...task.execution.args]), [
    ['validate'],
    ['fmt'],
    ['generate'],
    ['doctor'],
    ['migrate', 'status'],
    ['migrate', 'apply'],
    ['migrate', 'diff'],
    ['panel'],
  ]);
});

test('commands do not run the CLI in an untrusted workspace', async () => {
  const { commands, tasks, warnings } = await loadExtension(false);
  await commands.get('quartz.validate')();
  assert.equal(tasks.length, 0);
  assert.match(warnings[0], /Trust this workspace/);
});
