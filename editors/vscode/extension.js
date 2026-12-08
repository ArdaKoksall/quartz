const vscode = require('vscode');

function activate(context) {
  for (const [command, label] of [
    ['validate', 'Validate Workspace'],
    ['generate', 'Generate Go Client'],
  ]) {
    const subscription = vscode.commands.registerCommand(`quartz.${command}`, () => run(command, label));
    context.subscriptions.push(subscription);
  }
}

async function run(command, label) {
  if (!vscode.workspace.isTrusted) {
    vscode.window.showWarningMessage('Trust this workspace to run the Quartz CLI.');
    return;
  }
  const active = vscode.window.activeTextEditor?.document.uri;
  const folders = vscode.workspace.workspaceFolders ?? [];
  const folder = (active && vscode.workspace.getWorkspaceFolder(active)) ??
    (folders.length === 1 ? folders[0] : await vscode.window.showWorkspaceFolderPick());
  if (!folder) return;

  const root = await findWorkspaceRoot(folder, active);
  if (!root) {
    vscode.window.showWarningMessage('Open a folder with config.quartz or open a .quartz file inside it.');
    return;
  }

  const matchers = root.path === folder.uri.path ? ['$quartz'] : [];
  const task = new vscode.Task(
    { type: 'quartz', command, cwd: root.fsPath },
    folder,
    label,
    'Quartz',
    new vscode.ProcessExecution('quartz', [command], { cwd: root.fsPath }),
    matchers,
  );
  await vscode.tasks.executeTask(task);
}

async function findWorkspaceRoot(folder, active) {
  const folderURI = folder.uri.toString();
  let directory = active && vscode.workspace.getWorkspaceFolder(active)?.uri.toString() === folderURI
    ? vscode.Uri.joinPath(active, '..')
    : folder.uri;
  while (vscode.workspace.getWorkspaceFolder(directory)?.uri.toString() === folderURI) {
    try {
      const { type } = await vscode.workspace.fs.stat(vscode.Uri.joinPath(directory, 'config.quartz'));
      if (type & vscode.FileType.File) return directory;
    } catch (error) {
      if (error.code !== 'FileNotFound') throw error;
    }
    if (directory.path === folder.uri.path) break;
    directory = vscode.Uri.joinPath(directory, '..');
  }
}

module.exports = { activate };
