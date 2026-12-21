"""Regenerate the checked-in subsets. Normal builds need neither Python nor a download.

Use fonttools 4.69.1 and brotli 1.2.1 with the NotoSansSC[wght].ttf from
https://github.com/google/fonts/tree/main/ofl/notosanssc (SIL OFL 1.1).
Run pnpm install in desktop/frontend first for the pinned Inter variable face.
Then run python desktop/scripts/subset_ui_fonts.py path/to/NotoSansSC.ttf
"""
import hashlib
from pathlib import Path
import re
import sys

from fontTools import subset
from fontTools.ttLib import TTFont
from fontTools.varLib.instancer import instantiateVariableFont

DESKTOP = Path(__file__).resolve().parents[1]
TRAY = DESKTOP / "internal/tray"
WEB = DESKTOP / "frontend"
SOURCE_HASH = "a3041811a78c361b1de50f953c805e0244951c21c5bd412f7232ef0d899af0da"
INTER = WEB / "node_modules/@fontsource-variable/inter/files/inter-latin-wght-normal.woff2"


def characters(root):
    result = set()
    for path in sorted(root.rglob("*")):
        if path.suffix not in (".go", ".ts", ".tsx", ".json", ".md") or ".test." in path.name or path.name.endswith("_test.go"):
            continue
        result.update(re.findall(r"[\u3000-\u303f\u3400-\u9fff\uff01-\uffef]", path.read_text(encoding="utf-8")))
    return result


def reduced(source, chars):
    font = TTFont(source, recalcTimestamp=False)
    options = subset.Options()
    options.name_IDs = ["*"]  # Keep authorship, font license and variable weight names.
    options.hinting = False
    options.layout_features = []
    glyphs = subset.Subsetter(options)
    glyphs.populate(text="".join(sorted(chars)))
    glyphs.subset(font)
    return font


def native_faces(source, characters, name):
    font = reduced(source, characters)
    for weight in (450, 600):
        face = instantiateVariableFont(font, {"wght": weight}, inplace=False)
        face.flavor = None
        family = f"HypoMux {name.title()} {weight}"
        names = face["name"]
        for record in list(names.names):
            if record.nameID in (1, 2, 3, 4, 6, 16, 17, 25):
                names.names.remove(record)
        for key, text in {1: family, 2: "Regular", 3: family, 4: family, 6: family.replace(" ", "")}.items():
            names.setName(text, key, 3, 1, 0x409)
        face.save(TRAY / f"{name}-{weight}.ttf")


def main(source):
    if hashlib.sha256(source.read_bytes()).hexdigest() != SOURCE_HASH:
        raise SystemExit("Unexpected font source. Check the pinned upstream file before regenerating.")
    # Include common names and user data as well as the application's own
    # strings. A missing codepoint can still use a locally installed CJK face.
    common = {bytes((row, col)).decode("gb2312", "ignore")
              for row in range(0xb0, 0xd8) for col in range(0xa1, 0xff)}
    ui = characters(WEB / "src") | characters(DESKTOP / "internal")
    ui.update(characters(DESKTOP.parent / ".github/release-notes"))
    web = reduced(source, ui | common)
    web.flavor = "woff2"
    web.save(WEB / "static/noto-sans-sc-ui.woff2")

    # The native popup has a closed vocabulary. Static instances avoid
    # depending on OS support for variable fonts or installing a system font.
    latin = set(map(chr, range(32, 127))) | set("·—…")
    native_faces(source, characters(TRAY) | latin, "menu")
    native_faces(INTER, latin, "latin")


if __name__ == "__main__":
    main(Path(sys.argv[1]))
