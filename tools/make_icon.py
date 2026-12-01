"""Draws the app icon (installer/assets/icon.ico + icon.png) and the built-in hero picture."""
import os
from PIL import Image, ImageDraw, ImageFilter

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
A = os.path.join(ROOT, "installer", "assets")
os.makedirs(A, exist_ok=True)

S = 1024  # draw big, scale down for smooth edges
im = Image.new("RGBA", (S, S), (0, 0, 0, 0))
# rounded tile with a night-sky gradient
grad = Image.new("RGBA", (S, S))
gd = ImageDraw.Draw(grad)
for y in range(S):
    t = y / S
    gd.line([(0, y), (S, y)], fill=(int(18 + 8 * (1 - t)), int(30 + 10 * (1 - t)), int(56 + 14 * (1 - t)), 255))
mask = Image.new("L", (S, S), 0)
ImageDraw.Draw(mask).rounded_rectangle([24, 24, S - 24, S - 24], radius=220, fill=255)
im.paste(grad, (0, 0), mask)
d = ImageDraw.Draw(im)
# snow drift along the bottom
drift = Image.new("L", (S, S), 0)
ImageDraw.Draw(drift).ellipse([-200, 760, S + 200, 1400], fill=255)
drift = Image.composite(drift, Image.new("L", (S, S), 0), mask)
im.paste((236, 244, 252, 255), (0, 0), drift)
# glow behind the bulb
glow = Image.new("RGBA", (S, S), (0, 0, 0, 0))
ImageDraw.Draw(glow).ellipse([250, 260, 780, 790], fill=(255, 120, 30, 170))
glow = glow.filter(ImageFilter.GaussianBlur(90))
glow.putalpha(Image.composite(glow.getchannel("A"), Image.new("L", (S, S), 0), mask))
im = Image.alpha_composite(im, glow)
d = ImageDraw.Draw(im)
# wire
d.arc([-300, -620, S + 300, 330], start=20, end=160, fill=(20, 28, 40, 255), width=22)
# the bulb (rotated slightly)
b = Image.new("RGBA", (S, S), (0, 0, 0, 0))
bd = ImageDraw.Draw(b)
bd.rounded_rectangle([452, 230, 572, 350], radius=18, fill=(46, 58, 74, 255))          # socket
for i in range(3):
    bd.line([(462, 262 + i * 30), (562, 262 + i * 30)], fill=(70, 86, 106, 255), width=8)
import math
def drop(cx, cy, a, b, m=0.9):  # teardrop pointing down
    pts = []
    for i in range(240):
        t = 2 * math.pi * i / 240
        pts.append((cx + a * math.sin(t) * abs(math.sin(t / 2)) ** m, cy + b * math.cos(t)))
    return pts
bd.polygon(drop(512, 560, 205, 250), fill=(255, 106, 19, 255))                         # glass
bd.polygon(drop(470, 510, 55, 110, 1.4), fill=(255, 196, 140, 190))                     # highlight
b = b.rotate(-16, resample=Image.Resampling.BICUBIC, center=(512, 300))
im = Image.alpha_composite(im, b)
# a few snowflakes
d = ImageDraw.Draw(im)
for x, y, r in [(220, 220, 16), (800, 300, 12), (760, 560, 10), (240, 560, 12), (860, 160, 9), (160, 380, 8)]:
    d.ellipse([x - r, y - r, x + r, y + r], fill=(240, 248, 255, 230))

icon = im.resize((256, 256), Image.Resampling.LANCZOS)
icon.save(os.path.join(A, "icon.ico"), bitmap_format="bmp", sizes=[(16, 16), (20, 20), (24, 24), (32, 32), (40, 40), (48, 48), (64, 64), (128, 128), (256, 256)])
icon.save(os.path.join(A, "icon.png"))
print("icon done")

art = os.path.join(ROOT, "addon", "art", "center_screen.png")
if os.path.exists(art):
    h = Image.open(art).convert("RGB")
    h.thumbnail((1400, 700), Image.Resampling.LANCZOS)
    h.save(os.path.join(A, "hero.jpg"), quality=86, optimize=True, progressive=True)
    print("hero done", h.size)
