"""Christmas look: palette remap that keeps the original texture detail, plus
procedural festive art (snowflakes, candy cane, ornaments, wreath, lights, sky)."""
import math

import numpy as np
from PIL import Image, ImageDraw, ImageFilter

# ------------------------------------------------------------------ palette
RED = np.array([200, 22, 38], np.float32)        # Christmas red
DEEP_RED = np.array([130, 8, 22], np.float32)
GREEN = np.array([18, 140, 62], np.float32)      # evergreen
DEEP_GREEN = np.array([6, 70, 34], np.float32)
GOLD = np.array([255, 196, 70], np.float32)      # warm string-light gold
SNOW = np.array([238, 246, 255], np.float32)     # icy white
ICE = np.array([170, 215, 255], np.float32)
MIDNIGHT = np.array([10, 18, 48], np.float32)


def rgb_to_hsv(a):
    a = a.astype(np.float32) / 255.0
    r, g, b = a[..., 0], a[..., 1], a[..., 2]
    mx, mn = a[..., :3].max(-1), a[..., :3].min(-1)
    d = mx - mn
    h = np.zeros_like(mx)
    m = d > 1e-6
    rc = np.where(m, (mx - r) / np.where(m, d, 1), 0)
    gc = np.where(m, (mx - g) / np.where(m, d, 1), 0)
    bc = np.where(m, (mx - b) / np.where(m, d, 1), 0)
    h = np.where(r == mx, bc - gc, np.where(g == mx, 2.0 + rc - bc, 4.0 + gc - rc))
    h = (h / 6.0) % 1.0
    h = np.where(m, h, 0)
    s = np.where(mx > 1e-6, d / np.where(mx > 1e-6, mx, 1), 0)
    return h * 360.0, s, mx


def hsv_to_rgb(h, s, v):
    h = (h % 360.0) / 60.0
    i = np.floor(h).astype(np.int32) % 6
    f = h - np.floor(h)
    p, q, t = v * (1 - s), v * (1 - s * f), v * (1 - s * (1 - f))
    r = np.choose(i, [v, q, p, p, t, v])
    g = np.choose(i, [t, v, v, q, p, p])
    b = np.choose(i, [p, p, t, v, v, q])
    return np.stack([r, g, b], -1) * 255.0


def shift_to(h, s, v, hue, sat_boost=1.0, val_scale=1.0):
    """Move pixels to a target hue, keeping their own shading (value) and saturation."""
    return hsv_to_rgb(np.full_like(h, hue), np.clip(s * sat_boost, 0, 1), np.clip(v * val_scale, 0, 1))


def hue_weight(h, center, width, plateau=0.7):
    """1.0 within plateau*width of `center`, smooth falloff to 0 at `width`."""
    d = np.abs(((h - center + 180) % 360) - 180)
    t = np.clip((width - d) / (width * (1 - plateau)), 0, 1)
    return t * t * (3 - 2 * t)


def luminance(a):
    a = a.astype(np.float32)
    return (0.2126 * a[..., 0] + 0.7152 * a[..., 1] + 0.0722 * a[..., 2]) / 255.0


def tint_keep_detail(lum, color, gain=1.0):
    """Recolor to `color` while matching the original luminance, so shading and
    detail survive. Over-bright results roll off toward white like real light."""
    c = color / 255.0
    cl = max(1e-3, float(0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2]))
    base = c[None, None, :] * (lum[..., None] / cl) * gain
    peak = base.max(-1, keepdims=True)
    over = np.clip(peak - 1.0, 0, None)
    base = base / np.maximum(peak, 1.0)
    white_mix = np.clip(over * 0.35, 0, 0.6)
    return np.clip(base * (1 - white_mix) + white_mix, 0, 1) * 255.0


def classify(img):
    """Guess what a texture is so non-color data is never touched."""
    a = img.astype(np.float32)
    rgb = a[..., :3]
    mean = rgb.reshape(-1, 3).mean(0)
    std = rgb.reshape(-1, 3).std(0)
    # tangent-space normal maps: mean ~ (128,128,>200), blue high, low blue variance
    if abs(mean[0] - 128) < 28 and abs(mean[1] - 128) < 28 and mean[2] > 180 and std[2] < 40:
        return "normal"
    mx, mn = rgb.max(-1), rgb.min(-1)
    # channel masks (cosmetic banners/tags/patterns): mostly pure R / G / B pixels,
    # which the game tints at runtime - recoloring them would break team colors
    srt = np.sort(rgb, -1)
    pure = (srt[..., 2] > 170) & (srt[..., 1] < 50)
    colored = (mx - mn) > 40
    if colored.mean() > 0.05 and pure[colored].mean() > 0.8:
        return "mask"
    chroma = (mx - mn).mean()
    if chroma < 6:
        return "gray"  # masks / roughness / AO / grayscale albedo
    return "color"


def remap(img, strength=1.0, team=True, frost=0.25):
    """Main Christmas remap for colored textures.
    cyan/blue accents  -> evergreen + gold lights (team blue -> green)
    orange/yellow      -> Christmas red
    white/neutral      -> icy snow white with a hint of blue
    """
    out = img.astype(np.float32).copy()
    rgb = out[..., :3]
    h, s, v = rgb_to_hsv(rgb)
    lum = luminance(rgb)
    sat = np.clip((s - 0.15) / 0.2, 0, 1)

    w_blue = hue_weight(h, 205, 50) * sat           # Echo cyan / blue team
    w_orange = hue_weight(h, 30, 35) * sat          # orange team
    w_purple = hue_weight(h, 280, 40) * sat
    w_neutral = np.clip(1 - s / 0.18, 0, 1)

    green = shift_to(h, s, v, 142, 1.05, 0.78)   # evergreen
    red = shift_to(h, s, v, 354, 1.1, 0.92)      # Christmas red
    gold = shift_to(h, s, v, 42, 0.95, 1.0)      # warm string-light gold
    snow = rgb * (1 - frost) + frost * (lum[..., None] * SNOW * 1.05)

    # very bright cyan (emissive strips) turns into warm gold string lights
    bright = np.clip((lum - 0.55) / 0.15, 0, 1)
    blue_target = green * (1 - bright[..., None]) + gold * bright[..., None]
    if not team:
        blue_target = gold

    res = rgb
    res = res * (1 - w_neutral[..., None]) + snow * w_neutral[..., None]
    res = res * (1 - w_blue[..., None]) + blue_target * w_blue[..., None]
    res = res * (1 - w_orange[..., None]) + red * w_orange[..., None]
    res = res * (1 - w_purple[..., None]) + shift_to(h, s, v, 345, 1.0, 0.8) * w_purple[..., None]
    out[..., :3] = rgb * (1 - strength) + res * strength
    return np.clip(out, 0, 255).astype(np.uint8)


# ------------------------------------------------------------------ procedural art

def snowflake(size=256, seed=0, color=(255, 255, 255, 255), line=None):
    rng = np.random.default_rng(seed)
    S = size * 4
    im = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    d = ImageDraw.Draw(im)
    c = S / 2
    lw = line or max(2, S // 40)
    branches = [(rng.uniform(0.25, 0.8), rng.uniform(0.12, 0.32), rng.uniform(40, 65)) for _ in range(rng.integers(2, 4))]
    for k in range(6):
        ang = math.radians(k * 60 - 90)
        ex, ey = c + math.cos(ang) * S * 0.46, c + math.sin(ang) * S * 0.46
        d.line([(c, c), (ex, ey)], fill=color, width=lw)
        for pos, ln, spread in branches:
            px, py = c + math.cos(ang) * S * 0.46 * pos, c + math.sin(ang) * S * 0.46 * pos
            for sgn in (-1, 1):
                a2 = ang + sgn * math.radians(spread)
                d.line([(px, py), (px + math.cos(a2) * S * ln * 0.46, py + math.sin(a2) * S * ln * 0.46)], fill=color, width=max(2, lw * 3 // 4))
        d.ellipse([ex - lw * 1.2, ey - lw * 1.2, ex + lw * 1.2, ey + lw * 1.2], fill=color)
    d.regular_polygon((c, c, S * 0.07), 6, fill=color)
    return im.resize((size, size), Image.Resampling.LANCZOS)


def candy_cane(w=512, h=512, stripes=8, angle=45):
    y, x = np.mgrid[0:h, 0:w].astype(np.float32)
    a = math.radians(angle)
    t = (x * math.cos(a) + y * math.sin(a)) / (w / stripes)
    f = (t % 1.0)
    red_band = (f < 0.42).astype(np.float32)
    thin = ((f > 0.52) & (f < 0.58)).astype(np.float32)
    edge = np.clip(np.minimum(np.abs(f - 0.0), np.abs(f - 0.42)) * 40, 0, 1)
    base = SNOW[None, None] * (1 - red_band[..., None]) + RED[None, None] * red_band[..., None]
    base = base * (1 - thin[..., None] * 0.6) + DEEP_GREEN[None, None] * thin[..., None] * 0.6
    gloss = 0.85 + 0.15 * np.cos((y / h) * math.pi * 2)[..., None]
    img = np.clip(base * gloss * (0.9 + 0.1 * edge[..., None]), 0, 255)
    return np.dstack([img, np.full((h, w), 255, np.float32)]).astype(np.uint8)


def snow_sky(w=1024, h=512, seed=4, flakes=900):
    """Midnight sky with a red/green aurora and falling snow."""
    rng = np.random.default_rng(seed)
    y, x = np.mgrid[0:h, 0:w].astype(np.float32)
    v = y / h
    sky = MIDNIGHT * (0.6 + 0.6 * v[..., None])
    for band, col, ph in ((0.28, GREEN, 0.0), (0.38, RED, 2.1), (0.22, GOLD * 0.6, 4.0)):
        wave = band + 0.06 * np.sin(x / w * math.pi * 4 + ph) + 0.03 * np.sin(x / w * math.pi * 11 + ph * 2)
        g = np.exp(-((v - wave) ** 2) / 0.0035) * (0.55 + 0.45 * np.sin(x / w * math.pi * 7 + ph) ** 2)
        sky = sky + g[..., None] * col * 0.55
    im = Image.fromarray(np.clip(sky, 0, 255).astype(np.uint8)).convert("RGBA")
    layer = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    d = ImageDraw.Draw(layer)
    for _ in range(flakes):
        px, py = rng.uniform(0, w), rng.uniform(0, h)
        r = rng.choice([0.8, 1.2, 1.8, 2.6], p=[0.45, 0.3, 0.17, 0.08])
        a = int(rng.uniform(120, 255))
        d.ellipse([px - r, py - r, px + r, py + r], fill=(255, 255, 255, a))
    layer = layer.filter(ImageFilter.GaussianBlur(0.6))
    big = [snowflake(int(rng.uniform(18, 42)), seed=i, color=(255, 255, 255, 200)) for i in range(14)]
    for f in big:
        layer.alpha_composite(f, (int(rng.uniform(0, w - f.width)), int(rng.uniform(0, h - f.height))))
    im.alpha_composite(layer)
    return np.asarray(im)


def ornament_disc(size=1024):
    """Disc texture idea: glossy red ornament with a gold band and snowflake."""
    y, x = np.mgrid[0:size, 0:size].astype(np.float32)
    c = size / 2
    r = np.hypot(x - c, y - c) / c
    base = RED * (1.05 - 0.45 * r[..., None])
    band = ((r > 0.62) & (r < 0.74)).astype(np.float32)
    ridge = 0.75 + 0.25 * np.cos((r - 0.68) / 0.06 * math.pi)
    base = base * (1 - band[..., None]) + GOLD * ridge[..., None] * band[..., None]
    dots = ((r > 0.82) & (r < 0.94)) & (np.cos(np.arctan2(y - c, x - c) * 24) > 0.72)
    base[dots] = SNOW
    spec = np.exp(-(((x - c * 0.7) ** 2 + (y - c * 0.62) ** 2) / (2 * (size * 0.07) ** 2)))
    base = base + spec[..., None] * 160
    img = Image.fromarray(np.clip(base, 0, 255).astype(np.uint8)).convert("RGBA")
    fl = snowflake(int(size * 0.5), seed=7, color=(255, 236, 190, 255))
    img.alpha_composite(fl, (int(c - fl.width / 2), int(c - fl.height / 2)))
    return np.asarray(img)


def wreath_emblem(size=1024, seed=2):
    """Goal-crest idea: evergreen wreath, red berries, gold bow, snowflake center."""
    rng = np.random.default_rng(seed)
    S = size * 2
    im = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    d = ImageDraw.Draw(im)
    c = S / 2
    for i in range(1400):
        a = rng.uniform(0, math.tau)
        rr = rng.normal(0.34, 0.045) * S
        px, py = c + math.cos(a) * rr, c + math.sin(a) * rr
        la = a + math.pi / 2 + rng.normal(0, 0.6)
        ln = rng.uniform(0.03, 0.06) * S
        col = tuple(int(v) for v in (GREEN * rng.uniform(0.45, 1.25)).clip(0, 255)) + (255,)
        d.line([(px, py), (px + math.cos(la) * ln, py + math.sin(la) * ln)], fill=col, width=int(S * 0.012))
    for i in range(26):
        a = rng.uniform(0, math.tau)
        rr = rng.normal(0.34, 0.03) * S
        px, py = c + math.cos(a) * rr, c + math.sin(a) * rr
        br = S * rng.uniform(0.016, 0.026)
        d.ellipse([px - br, py - br, px + br, py + br], fill=(205, 20, 35, 255))
        d.ellipse([px - br * 0.45, py - br * 0.6, px - br * 0.05, py - br * 0.2], fill=(255, 160, 160, 255))
    # bow
    bx, by = c, c + S * 0.36
    for sgn in (-1, 1):
        d.polygon([(bx, by), (bx + sgn * S * 0.13, by - S * 0.07), (bx + sgn * S * 0.13, by + S * 0.06)], fill=(240, 180, 50, 255))
        d.polygon([(bx, by), (bx + sgn * S * 0.07, by + S * 0.17), (bx + sgn * S * 0.02, by + S * 0.18)], fill=(220, 160, 40, 255))
    d.ellipse([bx - S * 0.035, by - S * 0.035, bx + S * 0.035, by + S * 0.035], fill=(255, 210, 90, 255))
    im = im.resize((size, size), Image.Resampling.LANCZOS)
    fl = snowflake(int(size * 0.36), seed=11, color=(235, 245, 255, 255))
    im.alpha_composite(fl, (int(size / 2 - fl.width / 2), int(size / 2 - fl.height / 2)))
    return np.asarray(im)


def string_lights(w=1024, h=128, bulbs=16, seed=5):
    """Emissive strip idea: a wire with alternating red/green/gold bulbs."""
    rng = np.random.default_rng(seed)
    im = Image.new("RGBA", (w, h), (8, 12, 20, 255))
    glow = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    d, g = ImageDraw.Draw(im), ImageDraw.Draw(glow)
    pts = [(x, h * 0.32 + math.sin(x / w * math.pi * bulbs / 2) * h * 0.08) for x in range(0, w + 1, 4)]
    d.line(pts, fill=(30, 60, 30, 255), width=max(2, h // 32))
    cols = [(255, 40, 50), (40, 230, 90), (255, 200, 70), (120, 200, 255)]
    for i in range(bulbs):
        x = (i + 0.5) * w / bulbs
        y = h * 0.32 + math.sin(x / w * math.pi * bulbs / 2) * h * 0.08 + h * 0.18
        col = cols[i % len(cols)]
        rw, rh = h * 0.09, h * 0.16
        g.ellipse([x - rw * 3, y - rh * 2.4, x + rw * 3, y + rh * 2.4], fill=col + (150,))
        d.ellipse([x - rw, y - rh, x + rw, y + rh], fill=tuple(min(255, v + 60) for v in col) + (255,))
    glow = glow.filter(ImageFilter.GaussianBlur(h * 0.12))
    out = Image.alpha_composite(im, glow)
    return np.asarray(out)


def sprinkle_snowflakes(img, density=0.6, seed=0, color=(255, 255, 255), alpha=0.55):
    """Overlay faint snowflakes on a texture (keeps alpha channel)."""
    rng = np.random.default_rng(seed)
    h, w = img.shape[:2]
    layer = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    n = int(density * (w * h) / (96 * 96))
    for i in range(max(1, n)):
        sz = int(rng.uniform(0.04, 0.11) * min(w, h))
        if sz < 8:
            continue
        f = snowflake(sz, seed=int(rng.integers(0, 50)), color=color + (int(255 * alpha),))
        layer.alpha_composite(f, (int(rng.uniform(-sz / 2, w - sz / 2)), int(rng.uniform(-sz / 2, h - sz / 2))))
    base = Image.fromarray(img, "RGBA")
    a = base.getchannel("A")
    out = Image.alpha_composite(base.convert("RGBA"), layer)
    out.putalpha(a)
    return np.asarray(out)


def sparkle(img, density=0.004, seed=0):
    """Tiny glints like fresh snow (keeps alpha)."""
    rng = np.random.default_rng(seed)
    out = img.copy()
    h, w = img.shape[:2]
    n = int(w * h * density)
    ys, xs = rng.integers(0, h, n), rng.integers(0, w, n)
    a = rng.uniform(0.35, 0.9, n)[:, None]
    out[ys, xs, :3] = (out[ys, xs, :3] * (1 - a) + 255 * a).astype(np.uint8)
    return out


def frost_panel(img, seed=0):
    """Icy wall panels: cool frost tint, etched snowflakes, glints."""
    out = remap(img, frost=0.45)
    rgb = out[..., :3].astype(np.float32)
    rgb = rgb * 0.82 + ICE[None, None, :] * 0.18 * (rgb.mean(-1, keepdims=True) / 200.0)
    out[..., :3] = np.clip(rgb, 0, 255).astype(np.uint8)
    out = sprinkle_snowflakes(out, density=0.9, seed=seed, color=(240, 248, 255), alpha=0.5)
    return sparkle(out, 0.003, seed)


def festive_layer(bw, bh, seed=0):
    """The decoration of festive_frame on its own (bw x bh RGBA, transparent where nothing is drawn):
    string lights along the top, a snow drift along the bottom and a few faint corner snowflakes."""
    from PIL import ImageFilter
    layer = Image.new("RGBA", (bw, bh), (0, 0, 0, 0))
    # lights
    lh = max(24, int(bh * 0.11))
    strip = np.asarray(Image.fromarray(string_lights(bw, lh, bulbs=max(8, bw // 120), seed=seed))).astype(np.float32)
    a = np.clip((strip[..., :3].max(-1) - 30) * 3, 0, 255).astype(np.uint8)
    st = Image.fromarray(strip.astype(np.uint8), "RGBA"); st.putalpha(Image.fromarray(a))
    layer.alpha_composite(st, (0, 0))
    # snow drift
    rng = np.random.default_rng(seed)
    drift = Image.new("RGBA", (bw, bh), (0, 0, 0, 0))
    d = ImageDraw.Draw(drift)
    ph = rng.uniform(0, 6)
    top = bh * 0.93
    pts = [(x, top + math.sin(x / bw * math.pi * 5 + ph) * bh * 0.015 - math.sin(x / bw * math.pi * 1.3) * bh * 0.012) for x in range(0, bw + 8, 8)]
    d.polygon(pts + [(bw, bh), (0, bh)], fill=(244, 249, 255, 235))
    for _ in range(int(bw / 6)):
        x, y = rng.uniform(0, bw), rng.uniform(top - bh * 0.02, bh)
        r = rng.uniform(0.6, 1.8) * bw / 1600
        d.ellipse([x - r, y - r, x + r, y + r], fill=(255, 255, 255, 255))
    layer.alpha_composite(drift.filter(ImageFilter.GaussianBlur(max(0.6, bw / 2400))))
    # corner flakes
    for cx, cy in ((0.04, 0.2), (0.96, 0.22), (0.05, 0.82), (0.95, 0.8)):
        f = snowflake(int(bh * 0.13), seed=int(rng.integers(0, 40)), color=(235, 245, 255, 120))
        layer.alpha_composite(f, (int(cx * bw - f.width / 2), int(cy * bh - f.height / 2)))
    return layer


def festive_overlay(w, h, box=(0.016, 0.03, 0.87, 0.97), seed=0):
    """Full-size RGBA overlay (w x h) with festive_layer placed inside box; laid over a slide
    it gives the same picture as festive_frame."""
    x0, y0, x1, y1 = int(box[0] * w), int(box[1] * h), int(box[2] * w), int(box[3] * h)
    out = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    out.paste(festive_layer(x1 - x0, y1 - y0, seed), (x0, y0))
    return out


def festive_frame(img, box=(0.016, 0.03, 0.87, 0.97), seed=0):
    """Decorate an info slide without hiding it: string lights along the top,
    a snow drift along the bottom and a few faint corner snowflakes - all inside `box`."""
    h, w = img.shape[:2]
    x0, y0, x1, y1 = int(box[0] * w), int(box[1] * h), int(box[2] * w), int(box[3] * h)
    base = Image.fromarray(img, "RGBA")
    alpha = base.getchannel("A")
    layer = festive_layer(x1 - x0, y1 - y0, seed)
    region = base.crop((x0, y0, x1, y1)).convert("RGBA")
    region.alpha_composite(layer)
    out = base.copy()
    out.paste(region, (x0, y0))
    out.putalpha(alpha)
    return np.asarray(out)
