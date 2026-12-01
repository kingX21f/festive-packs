"""DDS + block-compressed texture codec (BC1/BC3/BC4/BC5/BC7, RGBA8).

Design rule: a replaced texture keeps the original's width, height, format and
mip count, so its byte size is identical and the original header is reused
byte-for-byte. Only the pixel payload changes.
"""
import io
import struct

import numpy as np
from PIL import Image

# DXGI formats we understand
BC1, BC1S, BC2, BC2S, BC3, BC3S = 71, 72, 74, 75, 77, 78
BC4, BC4S, BC5, BC5S = 80, 81, 83, 84
BC6U, BC6S, BC7, BC7S = 95, 96, 98, 99
RGBA8, RGBA8S, BGRA8, BGRA8S = 28, 29, 87, 91
R8 = 61

BLOCK_BYTES = {BC1: 8, BC1S: 8, BC4: 8, BC4S: 8,
               BC2: 16, BC2S: 16, BC3: 16, BC3S: 16, BC5: 16, BC5S: 16,
               BC6U: 16, BC6S: 16, BC7: 16, BC7S: 16}
PIXEL_BYTES = {RGBA8: 4, RGBA8S: 4, BGRA8: 4, BGRA8S: 4, R8: 1}
DECODE_AS = {BC1S: BC1, BC2S: BC2, BC3S: BC3, BC7S: BC7}
ENCODABLE = {BC1, BC1S, BC3, BC3S, BC4, BC5, BC7, BC7S, RGBA8, RGBA8S, BGRA8, BGRA8S, R8}

NAMES = {BC1: "BC1", BC1S: "BC1_SRGB", BC2: "BC2", BC2S: "BC2_SRGB", BC3: "BC3", BC3S: "BC3_SRGB",
         BC4: "BC4", BC4S: "BC4_SNORM", BC5: "BC5", BC5S: "BC5_SNORM", BC6U: "BC6H_UF16",
         BC6S: "BC6H_SF16", BC7: "BC7", BC7S: "BC7_SRGB", RGBA8: "RGBA8", RGBA8S: "RGBA8_SRGB",
         BGRA8: "BGRA8", BGRA8S: "BGRA8_SRGB", R8: "R8"}

FOURCC = {b"DXT1": BC1, b"DXT2": BC2, b"DXT3": BC2, b"DXT4": BC3, b"DXT5": BC3,
          b"ATI1": BC4, b"BC4U": BC4, b"ATI2": BC5, b"BC5U": BC5}


class TexInfo:
    def __init__(self, width, height, mips, fmt, data_offset, array_size=1, cubemap=False, depth=1):
        self.width, self.height, self.mips, self.fmt = width, height, max(1, mips), fmt
        self.data_offset, self.array_size, self.cubemap, self.depth = data_offset, array_size, cubemap, depth

    @property
    def name(self):
        return NAMES.get(self.fmt, f"dxgi{self.fmt}")

    def __repr__(self):
        extra = " cube" if self.cubemap else ""
        extra += f" x{self.array_size}" if self.array_size > 1 else ""
        return f"{self.width}x{self.height} {self.name} mips={self.mips}{extra}"


def level_size(fmt, w, h):
    if fmt in BLOCK_BYTES:
        return max(1, (w + 3) // 4) * max(1, (h + 3) // 4) * BLOCK_BYTES[fmt]
    if fmt in PIXEL_BYTES:
        return w * h * PIXEL_BYTES[fmt]
    raise ValueError(f"unsupported format {fmt}")


def chain_size(fmt, w, h, mips):
    return sum(level_size(fmt, max(1, w >> i), max(1, h >> i)) for i in range(mips))


def parse_dds(buf):
    if buf[:4] != b"DDS ":
        raise ValueError("not a DDS file")
    h, w = struct.unpack_from("<II", buf, 12)
    depth, mips = struct.unpack_from("<II", buf, 24)
    pf_flags, = struct.unpack_from("<I", buf, 80)
    fourcc = bytes(buf[84:88])
    bitcount, rmask = struct.unpack_from("<II", buf, 88)
    caps2, = struct.unpack_from("<I", buf, 112)
    cubemap = bool(caps2 & 0x200)
    off = 128
    array_size = 1
    if pf_flags & 0x4 and fourcc == b"DX10":
        fmt, dim, misc, array_size = struct.unpack_from("<IIII", buf, 128)
        cubemap = cubemap or bool(misc & 0x4)
        off = 148
    elif pf_flags & 0x4:
        if fourcc not in FOURCC:
            raise ValueError(f"unsupported fourcc {fourcc!r}")
        fmt = FOURCC[fourcc]
    elif bitcount == 32:
        fmt = RGBA8 if rmask == 0x000000FF else BGRA8
    else:
        raise ValueError("unsupported uncompressed DDS layout")
    return TexInfo(w, h, mips or 1, fmt, off, array_size, cubemap, depth or 1)


def make_dds_header(w, h, fmt, mips=1):
    """DX10-style header (used for previews and for headerless raw textures)."""
    flags = 0x1 | 0x2 | 0x4 | 0x1000 | (0x20000 if mips > 1 else 0)
    flags |= 0x80000 if fmt in BLOCK_BYTES else 0x8
    pitch = level_size(fmt, w, h) if fmt in BLOCK_BYTES else w * PIXEL_BYTES[fmt]
    hdr = bytearray(148)
    hdr[0:4] = b"DDS "
    struct.pack_into("<IIIIIII", hdr, 4, 124, flags, h, w, pitch, 0, mips)
    struct.pack_into("<II", hdr, 76, 32, 0x4)
    hdr[84:88] = b"DX10"
    caps = 0x1000 | (0x400008 if mips > 1 else 0)
    struct.pack_into("<I", hdr, 108, caps)
    struct.pack_into("<IIIII", hdr, 128, fmt, 3, 0, 1, 0)
    return bytes(hdr)


# ----------------------------------------------------------------- decoding

def _blocks_to_image(blocks, w, h, ch):
    bw, bh = max(1, (w + 3) // 4), max(1, (h + 3) // 4)
    img = blocks.reshape(bh, bw, 4, 4, ch).transpose(0, 2, 1, 3, 4).reshape(bh * 4, bw * 4, ch)
    return img[:h, :w]


def _decode_bc4(raw, n):
    b = np.frombuffer(raw, dtype="<u8", count=n)
    r0 = (b & 0xFF).astype(np.int32)
    r1 = ((b >> 8) & 0xFF).astype(np.int32)
    pal = np.zeros((n, 8), np.int32)
    pal[:, 0], pal[:, 1] = r0, r1
    big = r0 > r1
    for c in range(2, 8):
        pal[:, c] = np.where(big, ((8 - c) * r0 + (c - 1) * r1 + 3) // 7, 0)
    for c in range(2, 6):
        pal[:, c] = np.where(big, pal[:, c], ((6 - c) * r0 + (c - 1) * r1 + 2) // 5)
    pal[:, 6] = np.where(big, pal[:, 6], 0)
    pal[:, 7] = np.where(big, pal[:, 7], 255)
    idx = np.stack([((b >> np.uint64(16 + 3 * i)) & 7).astype(np.int32) for i in range(16)], 1)
    return np.take_along_axis(pal, idx, 1).astype(np.uint8)


def decode_level(raw, w, h, fmt):
    """Decode one mip level -> HxWx4 uint8 RGBA."""
    if fmt == R8:
        g = np.frombuffer(raw, np.uint8, count=w * h).reshape(h, w)
        return np.dstack([g, g, g, np.full_like(g, 255)])
    if fmt in PIXEL_BYTES:
        a = np.frombuffer(raw, np.uint8, count=w * h * 4).reshape(h, w, 4).copy()
        if fmt in (BGRA8, BGRA8S):
            a = a[..., [2, 1, 0, 3]]
        return a
    bw, bh = max(1, (w + 3) // 4), max(1, (h + 3) // 4)
    n = bw * bh
    if fmt in (BC4, BC5):
        bs = BLOCK_BYTES[fmt]
        arr = np.frombuffer(raw, np.uint8, count=n * bs).reshape(n, bs)
        r = _decode_bc4(arr[:, :8].tobytes(), n)
        g = _decode_bc4(arr[:, 8:16].tobytes(), n) if fmt == BC5 else r
        bl = np.zeros_like(r) if fmt == BC5 else r
        rgba = np.stack([r, g, bl, np.full_like(r, 255)], -1)
        return _blocks_to_image(rgba, w, h, 4)
    # BC1/2/3/7: let Pillow decode a padded single-level DDS
    pw, ph = bw * 4, bh * 4
    dds = make_dds_header(pw, ph, DECODE_AS.get(fmt, fmt), 1) + bytes(raw[:level_size(fmt, w, h)])
    im = Image.open(io.BytesIO(dds))
    im.load()
    a = np.asarray(im.convert("RGBA"))
    return a[:h, :w].copy()


def decode_dds(buf, info=None, level=0):
    info = info or parse_dds(buf)
    off = info.data_offset
    for i in range(level):
        off += level_size(info.fmt, max(1, info.width >> i), max(1, info.height >> i))
    w, h = max(1, info.width >> level), max(1, info.height >> level)
    return decode_level(buf[off:off + level_size(info.fmt, w, h)], w, h, info.fmt)


# ----------------------------------------------------------------- encoding

def _to_blocks(img, ch):
    h, w = img.shape[:2]
    bw, bh = max(1, (w + 3) // 4), max(1, (h + 3) // 4)
    pad = np.pad(img, ((0, bh * 4 - h), (0, bw * 4 - w), (0, 0)), mode="edge")
    return pad.reshape(bh, 4, bw, 4, ch).transpose(0, 2, 1, 3, 4).reshape(bh * bw, 16, ch)


def encode_bc4_blocks(v):
    """v: (N,16) uint8 -> (N,) uint64 BC4 blocks."""
    v = v.astype(np.int32)
    r0, r1 = v.max(1), v.min(1)
    n = len(v)
    pal = np.zeros((n, 8), np.int32)
    pal[:, 0], pal[:, 1] = r0, r1
    for c in range(2, 8):
        pal[:, c] = ((8 - c) * r0 + (c - 1) * r1 + 3) // 7
    idx = np.abs(v[:, :, None] - pal[:, None, :]).argmin(2).astype(np.uint64)
    flat = r0 == r1
    idx[flat] = 0
    out = r0.astype(np.uint64) | (r1.astype(np.uint64) << np.uint64(8))
    for i in range(16):
        out |= idx[:, i] << np.uint64(16 + 3 * i)
    return out


_W4 = np.array([0, 4, 9, 13, 17, 21, 26, 30, 34, 38, 43, 47, 51, 55, 60, 64], np.int32)


def _bc7_quant(e):
    """Pick best p-bit per endpoint; returns (q7 int (N,4), p (N,), rec (N,4))."""
    best = None
    for p in (0, 1):
        q = np.clip(np.rint((e - p) / 2.0), 0, 127).astype(np.int32)
        rec = q * 2 + p
        err = ((rec - e) ** 2).sum(1)
        if best is None:
            best = [q, np.full(len(e), p, np.int32), rec, err]
        else:
            m = err < best[3]
            best[0][m], best[1][m], best[2][m], best[3][m] = q[m], p, rec[m], err[m]
    return best[0], best[1], best[2]


def _bc7_indices(P, r0, r1):
    pal = ((64 - _W4)[None, :, None] * r0[:, None, :] + _W4[None, :, None] * r1[:, None, :] + 32) >> 6
    d = ((P[:, :, None, :] - pal[:, None, :, :]) ** 2).sum(3)
    return d.argmin(2), d.min(2).sum(1)


def encode_bc7_blocks(blocks, refine=2):
    """blocks: (N,16,4) uint8 -> (N,2) uint64 BC7 mode-6 blocks."""
    out = []
    for s in range(0, len(blocks), 8192):
        out.append(_encode_bc7_chunk(blocks[s:s + 8192], refine))
    return np.concatenate(out) if out else np.zeros((0, 2), np.uint64)


def _encode_bc7_chunk(blocks, refine):
    P = blocks.astype(np.float32)
    n = len(P)
    mean = P.mean(1)
    C = P - mean[:, None, :]
    cov = np.einsum("npi,npj->nij", C, C)
    v = np.tile(np.array([0.6, 0.5, 0.4, 0.3], np.float32), (n, 1))
    for _ in range(8):
        v = np.einsum("nij,nj->ni", cov, v)
        v /= np.linalg.norm(v, axis=1, keepdims=True) + 1e-9
    t = np.einsum("npi,ni->np", C, v)
    e0 = np.clip(mean + t.min(1)[:, None] * v, 0, 255)
    e1 = np.clip(mean + t.max(1)[:, None] * v, 0, 255)
    Pi = P.astype(np.int32)
    for it in range(refine + 1):
        q0, p0, r0 = _bc7_quant(e0)
        q1, p1, r1 = _bc7_quant(e1)
        idx, err = _bc7_indices(Pi, r0, r1)
        if it == refine:
            break
        # least-squares endpoint refinement from current indices
        wv = _W4[idx].astype(np.float32) / 64.0
        a = 1 - wv
        aa, ab, bb = (a * a).sum(1), (a * wv).sum(1), (wv * wv).sum(1)
        ap = np.einsum("np,npc->nc", a, P)
        bp = np.einsum("np,npc->nc", wv, P)
        det = aa * bb - ab * ab
        ok = np.abs(det) > 1e-6
        ne0 = np.where(ok[:, None], (bb[:, None] * ap - ab[:, None] * bp) / np.where(ok, det, 1)[:, None], e0)
        ne1 = np.where(ok[:, None], (aa[:, None] * bp - ab[:, None] * ap) / np.where(ok, det, 1)[:, None], e1)
        e0, e1 = np.clip(ne0, 0, 255), np.clip(ne1, 0, 255)
    # anchor index (pixel 0) must have MSB 0
    sw = idx[:, 0] >= 8
    q0[sw], q1[sw] = q1[sw].copy(), q0[sw].copy()
    p0[sw], p1[sw] = p1[sw].copy(), p0[sw].copy()
    idx[sw] = 15 - idx[sw]
    lo = np.full(n, 1 << 6, np.uint64)
    hi = np.zeros(n, np.uint64)

    def put(val, pos, width):
        nonlocal lo, hi
        val = val.astype(np.uint64) & np.uint64((1 << width) - 1)
        if pos + width <= 64:
            lo |= val << np.uint64(pos)
        elif pos >= 64:
            hi |= val << np.uint64(pos - 64)
        else:
            lw = 64 - pos
            lo |= (val & np.uint64((1 << lw) - 1)) << np.uint64(pos)
            hi |= val >> np.uint64(lw)

    pos = 7
    for c in range(4):
        put(q0[:, c], pos, 7); pos += 7
        put(q1[:, c], pos, 7); pos += 7
    put(p0, 63, 1)
    put(p1, 64, 1)
    put(idx[:, 0], 65, 3)
    for i in range(1, 16):
        put(idx[:, i], 68 + (i - 1) * 4, 4)
    return np.stack([lo, hi], 1)


def _pillow_bc(img, fmt):
    h, w = img.shape[:2]
    bw, bh = max(1, (w + 3) // 4), max(1, (h + 3) // 4)
    pad = np.pad(img, ((0, bh * 4 - h), (0, bw * 4 - w), (0, 0)), mode="edge")
    im = Image.fromarray(pad, "RGBA")
    b = io.BytesIO()
    im.save(b, "DDS", pixel_format="DXT1" if fmt in (BC1, BC1S) else "DXT5")
    data = b.getvalue()
    info = parse_dds(data)
    return data[info.data_offset:info.data_offset + level_size(fmt, w, h)]


def encode_level(img, fmt):
    """img: HxWx4 uint8 RGBA -> raw bytes for one mip level in `fmt`."""
    img = np.ascontiguousarray(img, dtype=np.uint8)
    if fmt == R8:
        return img[..., 0].tobytes()
    if fmt in (RGBA8, RGBA8S):
        return img.tobytes()
    if fmt in (BGRA8, BGRA8S):
        return img[..., [2, 1, 0, 3]].tobytes()
    if fmt in (BC1, BC1S, BC3, BC3S):
        return _pillow_bc(img, fmt)
    if fmt == BC4:
        return encode_bc4_blocks(_to_blocks(img[..., :1], 1)[:, :, 0]).astype("<u8").tobytes()
    if fmt == BC5:
        bl = _to_blocks(img[..., :2], 2)
        r = encode_bc4_blocks(bl[:, :, 0])
        g = encode_bc4_blocks(bl[:, :, 1])
        return np.stack([r, g], 1).astype("<u8").tobytes()
    if fmt in (BC7, BC7S):
        return encode_bc7_blocks(_to_blocks(img, 4)).astype("<u8").tobytes()
    raise ValueError(f"can't encode {NAMES.get(fmt, fmt)}")


def build_mips(img, mips):
    levels = [img]
    im = Image.fromarray(img, "RGBA")
    w, h = im.size
    for i in range(1, mips):
        lw, lh = max(1, w >> i), max(1, h >> i)
        levels.append(np.asarray(im.resize((lw, lh), Image.Resampling.BOX if i < 3 else Image.Resampling.LANCZOS)))
    return levels


def encode_chain(img, fmt, mips):
    return b"".join(encode_level(l, fmt) for l in build_mips(img, mips))


def replace_dds_pixels(orig_buf, new_img):
    """Re-encode `new_img` (HxWx4, any size - resized to fit) into the same
    format/size/mips as `orig_buf`, reusing its header verbatim."""
    info = parse_dds(orig_buf)
    if info.cubemap or info.array_size > 1 or info.depth > 1:
        raise ValueError("cubemaps/arrays/volumes are left untouched")
    if info.fmt not in ENCODABLE:
        raise ValueError(f"can't re-encode {info.name}")
    expect = chain_size(info.fmt, info.width, info.height, info.mips)
    if info.data_offset + expect > len(orig_buf):
        raise ValueError("DDS payload shorter than its header claims")
    if new_img.shape[1] != info.width or new_img.shape[0] != info.height:
        new_img = np.asarray(Image.fromarray(new_img, "RGBA").resize((info.width, info.height), Image.Resampling.LANCZOS))
    payload = encode_chain(new_img, info.fmt, info.mips)
    assert len(payload) == expect, (len(payload), expect)
    return bytes(orig_buf[:info.data_offset]) + payload + bytes(orig_buf[info.data_offset + expect:])
