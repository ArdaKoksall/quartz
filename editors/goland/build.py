"""Build the Quartz plugin ZIP against an installed GoLand SDK."""

import argparse
from io import BytesIO
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory
from zipfile import ZIP_DEFLATED, ZipFile


def resolve_ide_home(ide_home: Path) -> tuple[Path, Path]:
    if (ide_home / "Contents" / "lib").is_dir():
        ide_home = ide_home / "Contents"
    for candidate in (
        ide_home / "jbr" / "bin" / "javac",
        ide_home / "jbr" / "Contents" / "Home" / "bin" / "javac",
    ):
        if candidate.is_file():
            return ide_home, candidate
    raise FileNotFoundError(f"Could not find jbr javac inside {ide_home}")


def build(ide_home: Path, output: Path) -> None:
    ide_home, javac = resolve_ide_home(ide_home)
    source = Path(__file__).resolve().parent
    icon = source.parents[1] / "assets" / "quartz-file.png"

    with TemporaryDirectory(prefix="quartz-goland-") as temp:
        classes = Path(temp)
        subprocess.run(
            [str(javac), "-proc:none", "-classpath",
             str(ide_home / "lib/*"), "-d", str(classes),
             *map(str, sorted((source / "src").rglob("*.java")))],
            check=True,
        )

        jar = BytesIO()
        with ZipFile(jar, "w", ZIP_DEFLATED) as plugin:
            plugin.write(source / "plugin.xml", "META-INF/plugin.xml")
            plugin.write(source / "pluginIcon.svg", "META-INF/pluginIcon.svg")
            plugin.write(source.parents[1] / "LICENSE", "META-INF/LICENSE")
            plugin.write(icon, "icons/quartz.png")
            for entry in sorted(classes.rglob("*.class")):
                plugin.write(entry, entry.relative_to(classes).as_posix())

        output.parent.mkdir(parents=True, exist_ok=True)
        with ZipFile(output, "w", ZIP_DEFLATED) as package:
            package.writestr("quartz-language/lib/quartz-language.jar", jar.getvalue())


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("ide_home", type=Path, help="GoLand installation directory")
    parser.add_argument("output", type=Path, help="Path for the plugin ZIP")
    args = parser.parse_args()
    build(args.ide_home.resolve(), args.output.resolve())
