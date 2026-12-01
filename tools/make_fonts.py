"""Pre-renders the app's fonts into glyph atlases (installer/assets/fonts.bin).

The app draws everything itself, so it carries its text as anti-aliased glyph bitmaps at every
size and screen scale it uses. Fonts: Anton and Inter (both SIL Open Font License).

  python tools/make_fonts.py
"""
import os
import struct
import sys
import zlib

from PIL import Image, ImageDraw, ImageFont

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
OUT = os.path.join(ROOT, "installer", "assets", "fonts.bin")

FILES = {
    "anton": "/usr/share/fonts/truetype/google-fonts/ofl/anton/Anton-Regular.ttf",
    "inter": "/usr/share/fonts/opentype/inter/Inter-Regular.otf",
    "inter-medium": "/usr/share/fonts/opentype/inter/Inter-Medium.otf",
    "inter-semibold": "/usr/share/fonts/opentype/inter/Inter-SemiBold.otf",
    "inter-bold": "/usr/share/fonts/opentype/inter/Inter-Bold.otf",
}
# (face, logical px) the UI uses
FACES = [
    ("anton", 20), ("anton", 34), ("anton", 72),
    ("inter", 12), ("inter", 13), ("inter", 14), ("inter", 15),
    ("inter-medium", 13),
    ("inter-semibold", 12), ("inter-semibold", 13), ("inter-semibold", 14), ("inter-semibold", 15),
    ("inter-semibold", 16),
    ("inter-bold", 15), ("inter-bold", 20),
]
SCALES = [1.0, 1.25, 1.5, 1.75, 2.0]
CHARS = [chr(c) for c in range(32, 127)] + list("…’‘“”•–—×©°✓")


def render_face(path, px):
    font = ImageFont.truetype(path, px)
    ascent, descent = font.getmetrics()
    glyphs = []
    chars = [c for c in CHARS if font.getmask(c).size != (0, 0) or c == " "]
    for c in chars:
        adv = font.getlength(c)
        bbox = font.getbbox(c, anchor="ls")  # relative to baseline origin
        if bbox[2] <= bbox[0] or bbox[3] <= bbox[1]:
            glyphs.append((c, 0, 0, 0, 0, adv, b""))
            continue
        w, h = bbox[2] - bbox[0], bbox[3] - bbox[1]
        im = Image.new("L", (w, h), 0)
        ImageDraw.Draw(im).text((-bbox[0], -bbox[1]), c, font=font, fill=255, anchor="ls")
        glyphs.append((c, w, h, bbox[0], bbox[1], adv, im.tobytes()))
    kern = []
    if px >= 18:  # kerning only matters visibly for the bigger text
        printable = [c for c in chars if c.isalnum() or c in ".,'’-"]
        for a in printable:
            la = font.getlength(a)
            for b in printable:
                k = font.getlength(a + b) - la - font.getlength(b)
                if abs(k) >= 0.25:
                    kern.append((a, b, k))
    return ascent, descent, glyphs, kern


def main():
    out = bytearray(b"ECLF1")
    blobs = []
    for name, px in FACES:
        for s in SCALES:
            size = max(6, round(px * s))
            ascent, descent, glyphs, kern = render_face(FILES[name], size)
            b = bytearray()
            nm = name.encode()
            b += struct.pack("<B", len(nm)) + nm
            b += struct.pack("<HHhhH", px, round(s * 100), ascent, descent, len(glyphs))
            for c, w, h, bx, by, adv, bits in glyphs:
                b += struct.pack("<IHHhhf", ord(c), w, h, bx, by, adv) + bits
            b += struct.pack("<I", len(kern))
            for a, c, k in kern:
                b += struct.pack("<IIf", ord(a), ord(c), k)
            blobs.append(bytes(b))
    out += struct.pack("<I", len(blobs))
    for b in blobs:
        out += struct.pack("<I", len(b)) + b
    comp = zlib.compress(bytes(out), 9)
    os.makedirs(os.path.dirname(OUT), exist_ok=True)
    open(OUT, "wb").write(comp)
    print(f"{len(blobs)} atlases, {len(out) / 1e6:.1f} MB -> {len(comp) / 1e6:.2f} MB compressed: {OUT}")


if __name__ == "__main__":
    sys.exit(main())
