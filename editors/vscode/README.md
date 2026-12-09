# Quartz for VS Code

Quartz adds language support for `.quartz` schema, configuration, and migration metadata files. It includes the Quartz icon, TextMate highlighting, comment and bracket editing, and snippets for tables, foreign keys, and database configuration.

## Install

Get the VSIX from [Quartz on GitHub Releases](https://github.com/ArdaKoksall/quartz/releases). In VS Code, choose **Extensions → Install from VSIX…** or run the following command.

```sh
code --install-extension quartz-vscode-v0.2.0.vsix
```

Open a Quartz workspace and put the `quartz` CLI on the VS Code process's `PATH`. In a trusted workspace, open the Command Palette and run **Quartz: Validate Workspace** or **Quartz: Generate Go Client**. With a file open, the commands look for the closest `config.quartz` inside that workspace folder. Output appears in the task terminal.

## Build from source

From `editors/vscode`, use Node.js 24 and npm.

```sh
npm ci
npm test
npm run package
```
