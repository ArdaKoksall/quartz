# Quartz for GoLand

This plugin registers `.quartz` as a Quartz file type with the crystal icon. It highlights schema types, constraints, directives, configuration keys, strings, and comments. It also supports brace/parenthesis matching and line/block comment toggling.

Get the ZIP from [Quartz on GitHub Releases](https://github.com/ArdaKoksall/quartz/releases) when available, or build it with Python 3 and a GoLand 2026.3 installation.

```sh
python3 editors/goland/build.py /path/to/GoLand /tmp/quartz-goland-v0.4.0.zip
```

In GoLand, open **Settings → Plugins → Install Plugin from Disk** and select `quartz-goland-v0.4.0.zip` directly. This installer includes the icon and the language support.
