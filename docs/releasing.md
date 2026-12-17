# Quartz 0.4.0 release

This release adds Prisma-style database and migration lifecycle commands (`db create/drop/reset/truncate/seed/exec/push`, `migrate dev/diff/down/reset/resolve/verify`, `doctor`), destructive migration planning (`--allow-destructive`), composite `@@unique` selectors and rich filter conditions in `quartzgen`, an upgraded Quartz Panel with enums/FK overview and read-only SQL query runner, and 15 bug fixes across parsing, planning, introspection, codegen, panel, and editors. The [changelog](../CHANGELOG.md) lists all changes in scope.

## Build and verify

1. Run the Go, PostgreSQL, and editor checks in [Contributing](../CONTRIBUTING.md). Verify the generated example client is current.
2. With Go, Node.js, npm, zip, and the standard Linux archive utilities installed, prepare the packages from the repository root.

   ```sh
   npm --prefix editors/vscode ci
   bash scripts/package-release.sh v0.4.0
   (cd dist && sha256sum -c quartz-v0.4.0-sha256.txt)
   ```

   The build produces Linux, macOS, and Windows archives for amd64 and arm64 plus one VSIX. The tag must match the extension manifest version.
3. Use the archive for your platform to check `quartz --version` and run the [quickstart](../README.md). Install the VSIX in VS Code and open a workspace's schema to check the language mode and run Quartz commands.
4. To include a GoLand package, build it with the installed GoLand SDK. Upload this asset to the release draft separately.

   ```sh
   python3 editors/goland/build.py /path/to/GoLand dist/quartz-goland-v0.4.0.zip
   ```

## Publish

1. Merge the reviewed release commit into `master`. Tag that commit as `v0.4.0` and push the tag. The GitHub workflow retests the tagged source and creates a draft release with the CLI archives, VSIX, and checksums.
2. Inspect the draft and use the [changelog](../CHANGELOG.md) to review its notes. Confirm the attached archives and editor versions, then publish the release.
3. The VSIX can be distributed through GitHub Releases. For Marketplace distribution, confirm publisher ownership, set the manifest publisher to that account, and use the [VS Code publishing workflow](https://code.visualstudio.com/api/working-with-extensions/publishing-extension).

## Next milestones

Add composite primary keys (`@@id`), `@map`/`@@map` SQL naming, relation loading / nested writes in `quartzgen`, and a built-in language server (`quartz lsp`) for Go-to-definition and completions across editors.
