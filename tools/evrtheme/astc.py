"""ASTC (LDR, 2D) texture codec for Echo VR's Quest lobby screens.

Written from the Khronos ASTC specification. Two halves:

* decode_block / decode_image: a plain reference decoder for any LDR 2D block.
  Slow, but it reads everything (partitions, dual plane, every LDR endpoint
  mode, void-extent), so it can check the game's own textures and ours.
* encode_image: a small numpy encoder that writes one fixed, simple block layout
  per block size (1 partition, 1 plane, direct RGB or RGBA endpoints).
  Good enough for posters; nowhere near astcenc's quality, but dependency-free.
"""
import numpy as np

# ---------------------------------------------------------------- quant levels
# index -> (levels, trits, quints, bits)
QUANT = [
    (2, 0, 0, 1), (3, 1, 0, 0), (4, 0, 0, 2), (5, 0, 1, 0), (6, 1, 0, 1), (8, 0, 0, 3),
    (10, 0, 1, 1), (12, 1, 0, 2), (16, 0, 0, 4), (20, 0, 1, 2), (24, 1, 0, 3), (32, 0, 0, 5),
    (40, 0, 1, 3), (48, 1, 0, 4), (64, 0, 0, 6), (80, 0, 1, 4), (96, 1, 0, 5), (128, 0, 0, 7),
    (160, 0, 1, 5), (192, 1, 0, 6), (256, 0, 0, 8),
]
LEVEL_INDEX = {q[0]: i for i, q in enumerate(QUANT)}


def ise_bits(count, q):
    _, t, qn, n = QUANT[q]
    if t:
        return count * n + (8 * count + 4) // 5
    if qn:
        return count * n + (7 * count + 2) // 3
    return count * n


# ---------------------------------------------------------------- trits / quints
def _bits(v, hi, lo):
    return (v >> lo) & ((1 << (hi - lo + 1)) - 1)


def _trits_of(T):
    if _bits(T, 4, 2) == 7:
        C = (_bits(T, 7, 5) << 2) | _bits(T, 1, 0)
        t4 = t3 = 2
    else:
        C = _bits(T, 4, 0)
        if _bits(T, 6, 5) == 3:
            t4, t3 = 2, _bits(T, 7, 7)
        else:
            t4, t3 = _bits(T, 7, 7), _bits(T, 6, 5)
    if _bits(C, 1, 0) == 3:
        t2, t1 = 2, _bits(C, 4, 4)
        t0 = (_bits(C, 3, 3) << 1) | (_bits(C, 2, 2) & (1 - _bits(C, 3, 3)))
    elif _bits(C, 3, 2) == 3:
        t2, t1, t0 = 2, 2, _bits(C, 1, 0)
    else:
        t2, t1 = _bits(C, 4, 4), _bits(C, 3, 2)
        t0 = (_bits(C, 1, 1) << 1) | (_bits(C, 0, 0) & (1 - _bits(C, 1, 1)))
    return (t0, t1, t2, t3, t4)


def _quints_of(Q):
    if _bits(Q, 2, 1) == 3 and _bits(Q, 6, 5) == 0:
        q2 = (_bits(Q, 0, 0) << 2) | ((_bits(Q, 4, 4) & (1 - _bits(Q, 0, 0))) << 1) | \
             (_bits(Q, 3, 3) & (1 - _bits(Q, 0, 0)))
        q1 = q0 = 4
    else:
        if _bits(Q, 2, 1) == 3:
            q2 = 4
            C = (_bits(Q, 4, 3) << 3) | ((3 - _bits(Q, 6, 5)) << 1) | _bits(Q, 0, 0)
        else:
            q2 = _bits(Q, 6, 5)
            C = _bits(Q, 4, 0)
        if _bits(C, 2, 0) == 5:
            q1, q0 = 4, _bits(C, 4, 3)
        else:
            q1, q0 = _bits(C, 4, 3), _bits(C, 2, 0)
    return (q0, q1, q2)


TRIT_TABLE = [_trits_of(T) for T in range(256)]
QUINT_TABLE = [_quints_of(Q) for Q in range(128)]
# Encoding: first packed value that decodes to each digit combination.
TRIT_ENC = {}
for _T, _d in enumerate(TRIT_TABLE):
    TRIT_ENC.setdefault(_d, _T)
QUINT_ENC = {}
for _Q, _d in enumerate(QUINT_TABLE):
    QUINT_ENC.setdefault(_d, _Q)
assert len(TRIT_ENC) == 243 and len(QUINT_ENC) == 125


class Bits:
    """Little-endian bit reader over a Python int."""

    def __init__(self, value):
        self.v = value

    def get(self, pos, n):
        return (self.v >> pos) & ((1 << n) - 1) if n > 0 else 0


def ise_decode(reader, start, count, q):
    _, t, qn, n = QUANT[q]
    out = []
    # A short last trit/quint group reads past the end of the sequence: those bits are zero.
    reader = Bits(reader.get(start, ise_bits(count, q)))
    pos = 0
    if t:
        for g in range(0, count, 5):
            m = []
            T = 0
            for i, tb in enumerate((2, 2, 1, 2, 1)):
                m.append(reader.get(pos, n)); pos += n
                T |= reader.get(pos, tb) << (0, 2, 4, 5, 7)[i]; pos += tb
            for i, tv in enumerate(TRIT_TABLE[T]):
                if g + i < count:
                    out.append((tv << n) | m[i])
    elif qn:
        for g in range(0, count, 3):
            m = []
            Q = 0
            for i, qb in enumerate((3, 2, 2)):
                m.append(reader.get(pos, n)); pos += n
                Q |= reader.get(pos, qb) << (0, 3, 5)[i]; pos += qb
            for i, qv in enumerate(QUINT_TABLE[Q]):
                if g + i < count:
                    out.append((qv << n) | m[i])
    else:
        for _ in range(count):
            out.append(reader.get(pos, n)); pos += n
    return out


def ise_encode(values, q):
    """Return (int, bitcount) holding the ISE stream, LSB first."""
    _, t, qn, n = QUANT[q]
    acc = 0
    pos = 0
    mask = (1 << n) - 1

    def put(v, w):
        nonlocal acc, pos
        acc |= (v & ((1 << w) - 1)) << pos
        pos += w

    count = len(values)
    if t:
        for g in range(0, count, 5):
            grp = list(values[g:g + 5]) + [0] * (5 - len(values[g:g + 5]))
            T = TRIT_ENC[tuple(v >> n for v in grp)]
            for i, tb in enumerate((2, 2, 1, 2, 1)):
                put(grp[i] & mask, n)
                put(T >> (0, 2, 4, 5, 7)[i], tb)
    elif qn:
        for g in range(0, count, 3):
            grp = list(values[g:g + 3]) + [0] * (3 - len(values[g:g + 3]))
            Q = QUINT_ENC[tuple(v >> n for v in grp)]
            for i, qb in enumerate((3, 2, 2)):
                put(grp[i] & mask, n)
                put(Q >> (0, 3, 5)[i], qb)
    else:
        for v in values:
            put(v, n)
    total = ise_bits(count, q)
    return acc & ((1 << total) - 1), total


# ---------------------------------------------------------------- unquantization
def _rep(bit, width):
    return (1 << width) - 1 if bit else 0


def _unq_color(v, q):
    levels, t, qn, n = QUANT[q]
    if not t and not qn:
        # bit replication up to 8 bits
        out, have = 0, 0
        while have < 8:
            out = (out << n) | v
            have += n
        return out >> (have - 8)
    D = v >> n
    m = v & ((1 << n) - 1)
    a = m & 1
    b, c, d, e, f = [(m >> i) & 1 for i in range(1, 6)]
    A = _rep(a, 9)
    if t:
        B, C = {
            1: (0, 204),
            2: ((b << 8) | (b << 4) | (b << 2) | (b << 1), 93),
            3: ((c << 8) | (b << 7) | (c << 3) | (b << 2) | (c << 1) | b, 44),
            4: ((d << 8) | (c << 7) | (b << 6) | (d << 2) | (c << 1) | b, 22),
            5: ((e << 8) | (d << 7) | (c << 6) | (b << 5) | (e << 1) | d, 11),
            6: ((f << 8) | (e << 7) | (d << 6) | (c << 5) | (b << 4) | f, 5),
        }[n]
    else:
        B, C = {
            1: (0, 113),
            2: ((b << 8) | (b << 3) | (b << 2), 54),
            3: ((c << 8) | (b << 7) | (c << 2) | (b << 1) | c, 26),
            4: ((d << 8) | (c << 7) | (b << 6) | (d << 1) | c, 13),
            5: ((e << 8) | (d << 7) | (c << 6) | (b << 5) | e, 6),
        }[n]
    T = D * C + B
    T ^= A
    return (A & 0x80) | (T >> 2)


def _unq_weight(v, q):
    levels, t, qn, n = QUANT[q]
    if not t and not qn:
        out, have = 0, 0
        while have < 6:
            out = (out << n) | v
            have += n
        r = out >> (have - 6)
    elif n == 0:
        r = {3: [0, 32, 64], 5: [0, 16, 32, 48, 64]}[levels][v]
        return r
    else:
        D = v >> n
        m = v & ((1 << n) - 1)
        a, b, c = m & 1, (m >> 1) & 1, (m >> 2) & 1
        A = _rep(a, 7)
        if t:
            B, C = {1: (0, 50), 2: ((b << 6) | (b << 2) | b, 23),
                    3: ((c << 6) | (b << 5) | (c << 1) | b, 11)}[n]
        else:
            B, C = {1: (0, 28), 2: ((b << 6) | (b << 1) | b, 13)}[n]
        T = D * C + B
        T ^= A
        r = (A & 0x20) | (T >> 2)
    return r + 1 if r > 32 else r


COLOR_UNQ = [[_unq_color(v, q) for v in range(QUANT[q][0])] if q >= 4 or q in (0, 2) else []
             for q in range(21)]  # colors never use the 3- and 5-level ranges
WEIGHT_UNQ = [[_unq_weight(v, q) for v in range(QUANT[q][0])] for q in range(12)]


# ---------------------------------------------------------------- block mode
def decode_block_mode(bm):
    """-> (grid_w, grid_h, dual_plane, weight_quant) or None if reserved."""
    r = (bm >> 4) & 1
    H = (bm >> 9) & 1
    D = (bm >> 10) & 1
    A = (bm >> 5) & 3
    if bm & 3:
        r |= (bm & 3) << 1
        B = (bm >> 7) & 3
        k = (bm >> 2) & 3
        if k == 0:
            x, y = B + 4, A + 2
        elif k == 1:
            x, y = B + 8, A + 2
        elif k == 2:
            x, y = A + 2, B + 8
        else:
            B &= 1
            if bm & 0x100:
                x, y = B + 2, A + 2
            else:
                x, y = A + 2, B + 6
    else:
        r |= ((bm >> 2) & 3) << 1
        if ((bm >> 2) & 3) == 0:
            return None
        B = (bm >> 9) & 3
        k = (bm >> 7) & 3
        if k == 0:
            x, y = 12, A + 2
        elif k == 1:
            x, y = A + 2, 12
        elif k == 2:
            x, y = A + 6, B + 6
            D = H = 0
        else:
            k2 = (bm >> 5) & 3
            if k2 == 0:
                x, y = 6, 10
            elif k2 == 1:
                x, y = 10, 6
            else:
                return None
    q = (r - 2) + 6 * H
    return x, y, bool(D), q


def encode_block_mode(gw, gh, q):
    """Find the 11-bit block mode for a single-plane grid (searches all modes)."""
    for bm in range(2048):
        if (bm & 0x1FF) == 0x1FC:
            continue
        d = decode_block_mode(bm)
        if d and d == (gw, gh, False, q):
            return bm
    raise ValueError("no block mode for %dx%d q%d" % (gw, gh, q))


# ---------------------------------------------------------------- partitions
def _hash52(p):
    p &= 0xFFFFFFFF
    p ^= p >> 15
    p = (p * 0xEEDE0891) & 0xFFFFFFFF
    p ^= p >> 5
    p = (p + (p << 16)) & 0xFFFFFFFF
    p ^= p >> 7
    p ^= p >> 3
    p = (p ^ (p << 6)) & 0xFFFFFFFF
    p ^= p >> 17
    return p


def select_partition(seed, x, y, z, count, small):
    if small:
        x, y, z = x << 1, y << 1, z << 1
    seed += (count - 1) * 1024
    rnum = _hash52(seed)
    s = [(rnum >> sh) & 0xF for sh in (0, 4, 8, 12, 16, 20, 24, 28, 18, 22, 26)]
    s.append(((rnum >> 30) | (rnum << 2)) & 0xF)
    s = [v * v for v in s]
    if seed & 1:
        sh1 = 4 if seed & 2 else 5
        sh2 = 6 if count == 3 else 5
    else:
        sh1 = 6 if count == 3 else 5
        sh2 = 4 if seed & 2 else 5
    sh3 = sh1 if seed & 0x10 else sh2
    s1, s2, s3, s4, s5, s6, s7, s8 = [s[i] >> (sh1 if i % 2 == 0 else sh2) for i in range(8)]
    s9, s10, s11, s12 = [v >> sh3 for v in s[8:12]]
    a = (s1 * x + s2 * y + s11 * z + (rnum >> 14)) & 0x3F
    b = (s3 * x + s4 * y + s12 * z + (rnum >> 10)) & 0x3F
    c = (s5 * x + s6 * y + s9 * z + (rnum >> 6)) & 0x3F
    d = (s7 * x + s8 * y + s10 * z + (rnum >> 2)) & 0x3F
    if count < 4:
        d = 0
    if count < 3:
        c = 0
    if a >= b and a >= c and a >= d:
        return 0
    if b >= c and b >= d:
        return 1
    if c >= d:
        return 2
    return 3


# ---------------------------------------------------------------- endpoints
def _clamp(v):
    return 0 if v < 0 else 255 if v > 255 else v


def _blue_contract(r, g, b, a):
    return ((r + b) >> 1, (g + b) >> 1, b, a)


def _bts(a, b):
    """bit_transfer_signed: (offset, base)"""
    b = (b >> 1) | (a & 0x80)
    a = (a >> 1) & 0x3F
    if a & 0x20:
        a -= 0x40
    return a, b


def decode_endpoints(cem, v):
    """-> (e0, e1) RGBA 8-bit tuples, or None for HDR modes."""
    if cem == 0:
        return (v[0],) * 3 + (255,), (v[1],) * 3 + (255,)
    if cem == 1:
        l0 = (v[0] >> 2) | (v[1] & 0xC0)
        l1 = min(255, l0 + (v[1] & 0x3F))
        return (l0,) * 3 + (255,), (l1,) * 3 + (255,)
    if cem == 4:
        return (v[0],) * 3 + (v[2],), (v[1],) * 3 + (v[3],)
    if cem == 5:
        o0, b0 = _bts(v[1], v[0])
        o1, b1 = _bts(v[3], v[2])
        return (b0,) * 3 + (b1,), tuple(_clamp(x) for x in (b0 + o0,) * 3 + (b1 + o1,))
    if cem == 6:
        return tuple((v[i] * v[3]) >> 8 for i in range(3)) + (255,), (v[0], v[1], v[2], 255)
    if cem in (8, 12):
        a0, a1 = (v[6], v[7]) if cem == 12 else (255, 255)
        if v[1] + v[3] + v[5] >= v[0] + v[2] + v[4]:
            return (v[0], v[2], v[4], a0), (v[1], v[3], v[5], a1)
        return _blue_contract(v[1], v[3], v[5], a1), _blue_contract(v[0], v[2], v[4], a0)
    if cem in (9, 13):
        o, b = [], []
        for i in range(0, 8 if cem == 13 else 6, 2):
            oo, bb = _bts(v[i + 1], v[i])
            o.append(oo); b.append(bb)
        if cem == 9:
            o.append(0); b.append(255)
        if o[0] + o[1] + o[2] >= 0:
            return tuple(b), tuple(_clamp(b[i] + o[i]) for i in range(4))
        e0 = _blue_contract(*[b[i] + o[i] for i in range(4)])
        e1 = _blue_contract(*b)
        return tuple(_clamp(x) for x in e0), tuple(_clamp(x) for x in e1)
    if cem == 10:
        return tuple((v[i] * v[3]) >> 8 for i in range(3)) + (v[4],), (v[0], v[1], v[2], v[5])
    return None


# ---------------------------------------------------------------- decode
ERROR = (255, 0, 255, 255)


def infill_weights(grid, gw, gh, bw, bh):
    """Bilinear weight infill from a gw x gh grid to a bw x bh block."""
    ds = (1024 + bw // 2) // (bw - 1)
    dt = (1024 + bh // 2) // (bh - 1)
    out = []
    for t in range(bh):
        for s in range(bw):
            gs = (ds * s * (gw - 1) + 32) >> 6
            gt = (dt * t * (gh - 1) + 32) >> 6
            js, fs, jt, ft = gs >> 4, gs & 0xF, gt >> 4, gt & 0xF
            v0 = js + jt * gw
            w11 = (fs * ft + 8) >> 4
            w10 = ft - w11
            w01 = fs - w11
            w00 = 16 - fs - ft + w11
            p = lambda i: grid[i] if i < len(grid) else 0  # noqa: E731 (edge texels have 0 weight)
            out.append((p(v0) * w00 + p(v0 + 1) * w01 + p(v0 + gw) * w10 + p(v0 + gw + 1) * w11 + 8) >> 4)
    return out


def decode_block(block, bw, bh, srgb=False):
    """Decode one 16-byte block -> list of bw*bh RGBA tuples (8-bit)."""
    val = int.from_bytes(block, "little")
    r = Bits(val)
    n = bw * bh
    if (val & 0x1FF) == 0x1FC:  # void extent
        if r.get(9, 1):  # HDR
            return [ERROR] * n
        c = tuple(r.get(64 + 16 * i, 16) >> 8 for i in range(4))
        return [c] * n
    mode = decode_block_mode(val & 0x7FF)
    if mode is None:
        return [ERROR] * n
    gw, gh, dual, wq = mode
    if gw > bw or gh > bh:
        return [ERROR] * n
    nw = gw * gh * (2 if dual else 1)
    wbits = ise_bits(nw, wq)
    if nw > 64 or wbits < 24 or wbits > 96:
        return [ERROR] * n
    parts = r.get(11, 2) + 1
    if dual and parts == 4:
        return [ERROR] * n
    below = 128 - wbits
    if parts == 1:
        cems = [r.get(13, 4)]
        cstart = 17
    else:
        seed = r.get(13, 10)
        enc = r.get(23, 6)
        if enc & 3:
            hi = 3 * parts - 4
            below -= hi
            enc |= r.get(below, hi) << 6
            base = (enc & 3) - 1
            cems = [(((enc >> (2 + i)) & 1) + base) << 2 for i in range(parts)]
            for i in range(parts):
                cems[i] |= (enc >> (2 + parts + 2 * i)) & 3
        else:
            cems = [(enc >> 2) & 0xF] * parts
        cstart = 29
    ccs = None
    if dual:
        below -= 2
        ccs = r.get(below, 2)
    ncol = sum(((c >> 2) + 1) * 2 for c in cems)
    if ncol > 18:
        return [ERROR] * n
    cbits = below - cstart
    cq = None
    for q in range(20, 3, -1):
        if ise_bits(ncol, q) <= cbits:
            cq = q
            break
    if cq is None:
        return [ERROR] * n
    cvals = [COLOR_UNQ[cq][x] for x in ise_decode(r, cstart, ncol, cq)]
    eps = []
    k = 0
    for c in cems:
        cnt = ((c >> 2) + 1) * 2
        e = decode_endpoints(c, cvals[k:k + cnt])
        if e is None:
            return [ERROR] * n
        eps.append(e)
        k += cnt
    # weights: stored bit-reversed from the top of the block
    rev = int("{:0128b}".format(val)[::-1], 2)
    wv = [WEIGHT_UNQ[wq][x] for x in ise_decode(Bits(rev), 0, nw, wq)]
    if dual:
        p0 = infill_weights(wv[0::2], gw, gh, bw, bh)
        p1 = infill_weights(wv[1::2], gw, gh, bw, bh)
    else:
        p0 = infill_weights(wv, gw, gh, bw, bh)
        p1 = None
    out = []
    small = n < 31
    for t in range(bh):
        for s in range(bw):
            i = t * bw + s
            part = select_partition(seed, s, t, 0, parts, small) if parts > 1 else 0
            e0, e1 = eps[part]
            px = []
            for ch in range(4):
                w = p1[i] if (dual and ch == ccs) else p0[i]
                if srgb:
                    c0, c1 = (e0[ch] << 8) | 0x80, (e1[ch] << 8) | 0x80
                else:
                    c0, c1 = e0[ch] * 257, e1[ch] * 257
                px.append(((c0 * (64 - w) + c1 * w + 32) >> 6) >> 8)
            out.append(tuple(px))
    return out


def level_size(w, h, bw, bh):
    return ((w + bw - 1) // bw) * ((h + bh - 1) // bh) * 16


def chain_size(w, h, bw, bh, mips):
    total = 0
    for _ in range(mips):
        total += level_size(w, h, bw, bh)
        w, h = max(1, w // 2), max(1, h // 2)
    return total


def decode_image(data, w, h, bw, bh, srgb=False, step=1):
    """Decode one level -> HxWx4 uint8. step>1 decodes every step-th block only
    (and returns the smaller picture) for quick looks at big textures."""
    bx, by = (w + bw - 1) // bw, (h + bh - 1) // bh
    cols = range(0, bx, step)
    rows = range(0, by, step)
    img = np.zeros((len(rows) * bh, len(cols) * bw, 4), np.uint8)
    for oy, j in enumerate(rows):
        for ox, i in enumerate(cols):
            o = (j * bx + i) * 16
            px = decode_block(data[o:o + 16], bw, bh, srgb)
            img[oy * bh:(oy + 1) * bh, ox * bw:(ox + 1) * bw] = np.array(px, np.uint8).reshape(bh, bw, 4)
    if step == 1:
        img = img[:h, :w]
    return img


def block_stats(data, bw, bh):
    """Count what the blocks in data use: {(kind, detail): count}."""
    stats = {}
    for o in range(0, len(data), 16):
        val = int.from_bytes(data[o:o + 16], "little")
        if (val & 0x1FF) == 0x1FC:
            key = ("void",)
        else:
            mode = decode_block_mode(val & 0x7FF)
            parts = ((val >> 11) & 3) + 1
            cem = (val >> 13) & 0xF if parts == 1 else ((val >> 23) & 0x3F)
            key = ("blk", mode, parts, cem)
        stats[key] = stats.get(key, 0) + 1
    return stats


# =============================================================== encoder (numpy)
def _nearest_table(unq, top):
    """For every target 0..top -> the stored value whose unquantized level is nearest."""
    unq = np.asarray(unq)
    return np.abs(np.arange(top + 1)[:, None] - unq[None, :]).argmin(1).astype(np.int64)


def color_quant_for(n_values, color_bits):
    for q in range(20, 3, -1):
        if ise_bits(n_values, q) <= color_bits:
            return q
    return None


def infill_matrix(gw, gh, bw, bh):
    """Integer infill weights: texel t = (sum_g M[t, g] * grid[g] + 8) >> 4."""
    M = np.zeros((bw * bh, gw * gh), np.int64)
    ds = (1024 + bw // 2) // (bw - 1)
    dt = (1024 + bh // 2) // (bh - 1)
    for t in range(bh):
        for s in range(bw):
            gs = (ds * s * (gw - 1) + 32) >> 6
            gt = (dt * t * (gh - 1) + 32) >> 6
            js, fs, jt, ft = gs >> 4, gs & 0xF, gt >> 4, gt & 0xF
            v0 = js + jt * gw
            w11 = (fs * ft + 8) >> 4
            for idx, wt in ((v0, 16 - fs - ft + w11), (v0 + 1, fs - w11), (v0 + gw, ft - w11), (v0 + gw + 1, w11)):
                if wt:
                    M[t * bw + s, idx] += wt
    return M


def _ise_layout(count, q):
    """Bit positions of an ISE stream: list of (kind, index, bit) per stream bit.
    kind 'm' = low bits of value index, 't' = packed trit/quint byte of group index."""
    _, t, qn, n = QUANT[q]
    lay = []
    if t:
        for g in range(0, count, 5):
            for i, (lo, w) in enumerate(((0, 2), (2, 2), (4, 1), (5, 2), (7, 1))):
                lay += [("m", g + i, b) for b in range(n)]
                lay += [("t", g // 5, lo + b) for b in range(w)]
    elif qn:
        for g in range(0, count, 3):
            for i, (lo, w) in enumerate(((0, 3), (3, 2), (5, 2))):
                lay += [("m", g + i, b) for b in range(n)]
                lay += [("t", g // 3, lo + b) for b in range(w)]
    else:
        for i in range(count):
            lay += [("m", i, b) for b in range(n)]
    return lay[:ise_bits(count, q)]


def _ise_bits_array(vals, q):
    """vals: N x count ISE values -> N x nbits uint8 stream bits."""
    _, t, qn, n = QUANT[q]
    N, count = vals.shape
    lay = _ise_layout(count, q)
    packed = None
    if t or qn:
        k = 5 if t else 3
        base = 3 if t else 5
        enc = np.zeros(base ** k, np.int64)
        table = TRIT_ENC if t else QUINT_ENC
        for digits, code in table.items():
            enc[sum(d * base ** i for i, d in enumerate(digits))] = code
        groups = (count + k - 1) // k
        hi = np.zeros((N, groups * k), np.int64)
        hi[:, :count] = vals >> n
        hi = hi.reshape(N, groups, k)
        packed = enc[(hi * (base ** np.arange(k))).sum(-1)]
    out = np.zeros((N, len(lay)), np.uint8)
    for col, (kind, idx, bit) in enumerate(lay):
        if kind == "m":
            if idx < count:
                out[:, col] = (vals[:, idx] >> bit) & 1
        else:
            out[:, col] = (packed[:, idx] >> bit) & 1
    return out


class _Config:
    def __init__(self, bw, bh, gw, gh, wq):
        self.bw, self.bh, self.gw, self.gh, self.wq = bw, bh, gw, gh, wq
        self.mode = encode_block_mode(gw, gh, wq)
        self.wbits = ise_bits(gw * gh, wq)
        self.cq = color_quant_for(6, 128 - 17 - self.wbits)
        assert 24 <= self.wbits <= 96 and self.cq is not None
        self.Mi = infill_matrix(gw, gh, bw, bh)                 # T x G ints (sum 16 per texel)
        self.pinv = np.linalg.pinv(self.Mi / 16.0)              # G x T
        self.cunq = np.array(COLOR_UNQ[self.cq])
        self.cnear = _nearest_table(self.cunq, 255)
        self.wunq = np.array(WEIGHT_UNQ[wq])
        self.wnear = _nearest_table(self.wunq, 64)


CONFIGS = {
    (8, 8): [(8, 8, 0), (6, 6, 2), (5, 5, 5), (8, 5, 2), (6, 5, 4), (4, 4, 8)],
    (6, 6): [(6, 6, 2), (5, 5, 5), (6, 5, 4), (4, 4, 8), (6, 6, 3), (4, 4, 11)],
    (4, 4): [(4, 4, 5), (4, 4, 7), (4, 4, 8), (4, 4, 9), (4, 4, 11)],
}
# Echo VR's texture format numbers for (s)RGB ASTC = Vulkan's number - 84 (4x4 = 74, 6x6 = 82, 8x8 = 88).
FORMAT_CODE = {(4, 4): 74, (6, 6): 82, (8, 8): 88}
_CFG_CACHE = {}


def _configs(bw, bh):
    key = (bw, bh)
    if key not in _CFG_CACHE:
        if key not in CONFIGS:
            raise ValueError("no encoder settings for %dx%d blocks" % key)
        _CFG_CACHE[key] = [_Config(bw, bh, gw, gh, q) for gw, gh, q in CONFIGS[key]]
    return _CFG_CACHE[key]


def _quantize_endpoints(cfg, e0, e1):
    """float endpoints N x 3 -> (ise N x 6, decoded e0 N x 3, decoded e1 N x 3), ordered so the
    decoder never blue-contracts (sum(e1) >= sum(e0))."""
    q0 = cfg.cnear[np.clip(np.rint(e0), 0, 255).astype(np.int64)]
    q1 = cfg.cnear[np.clip(np.rint(e1), 0, 255).astype(np.int64)]
    d0, d1 = cfg.cunq[q0], cfg.cunq[q1]
    swap = d1.sum(1) < d0.sum(1)
    q0[swap], q1[swap] = q1[swap].copy(), q0[swap].copy()
    d0, d1 = cfg.cunq[q0], cfg.cunq[q1]
    ise = np.stack([q0[:, 0], q1[:, 0], q0[:, 1], q1[:, 1], q0[:, 2], q1[:, 2]], 1)
    return ise, d0, d1


def _fit_weights(cfg, P, d0, d1):
    """Ideal texel weights for decoded endpoints -> quantized grid (ISE) + texel weights 0..64."""
    axis = (d1 - d0).astype(np.float64)
    ll = (axis * axis).sum(1)
    t = ((P - d0[:, None, :]) * axis[:, None, :]).sum(2) / np.maximum(ll, 1e-9)[:, None]
    t = np.clip(t, 0, 1) * 64
    t[ll < 1e-9] = 0
    grid = np.clip(t @ cfg.pinv.T, 0, 64)
    gi = cfg.wnear[np.rint(grid).astype(np.int64)]
    gw = cfg.wunq[gi]
    tw = (gw @ cfg.Mi.T + 8) >> 4
    return gi, tw


def _decode_pixels(d0, d1, tw):
    c0 = (d0 * 257)[:, None, :]
    c1 = (d1 * 257)[:, None, :]
    w = tw[:, :, None]
    return ((c0 * (64 - w) + c1 * w + 32) >> 6) >> 8


def _encode_config(cfg, P, start=None):
    """P: N x T x 3 float -> (ise_colors, grid_ise, decoded N x T x 3, sse)."""
    N = P.shape[0]
    if start is None:
        mean = P.mean(1)
        X = P - mean[:, None, :]
        cov = np.einsum("nti,ntj->nij", X, X)
        v = np.ones((N, 3)) / np.sqrt(3)
        for _ in range(8):
            v = np.einsum("nij,nj->ni", cov, v)
            v /= np.maximum(np.linalg.norm(v, axis=1), 1e-9)[:, None]
        proj = (X * v[:, None, :]).sum(2)
        e0 = mean + proj.min(1)[:, None] * v
        e1 = mean + proj.max(1)[:, None] * v
    else:
        e0, e1 = start
    best = None
    for it in range(3):
        cise, d0, d1 = _quantize_endpoints(cfg, e0, e1)
        gi, tw = _fit_weights(cfg, P, d0, d1)
        dec = _decode_pixels(d0, d1, tw)
        sse = ((dec - P) ** 2).sum((1, 2))
        if best is None:
            best = [cise, gi, dec, sse]
        else:
            better = sse < best[3]
            for k, val in enumerate((cise, gi, dec, sse)):
                best[k][better] = val[better]
        if it == 2:
            break
        # refine endpoints by least squares on the texel weights we got
        a = tw / 64.0
        b = 1 - a
        s_bb, s_ab, s_aa = (b * b).sum(1), (a * b).sum(1), (a * a).sum(1)
        det = s_bb * s_aa - s_ab * s_ab
        rb = (b[:, :, None] * P).sum(1)
        ra = (a[:, :, None] * P).sum(1)
        ok = np.abs(det) > 1e-6
        dets = np.where(ok, det, 1)[:, None]
        n0 = (s_aa[:, None] * rb - s_ab[:, None] * ra) / dets
        n1 = (s_bb[:, None] * ra - s_ab[:, None] * rb) / dets
        e0 = np.where(ok[:, None], n0, d0)
        e1 = np.where(ok[:, None], n1, d1)
    return best


def _pack_blocks(cfg, cise, gi):
    N = cise.shape[0]
    bits = np.zeros((N, 128), np.uint8)
    for b in range(11):
        bits[:, b] = (cfg.mode >> b) & 1
    bits[:, 16] = 1  # CEM 8 (LDR RGB direct) at bits 13..16; 1 partition = 0 at bits 11..12
    cb = _ise_bits_array(cise, cfg.cq)
    bits[:, 17:17 + cb.shape[1]] = cb
    wb = _ise_bits_array(gi, cfg.wq)
    bits[:, 127 - np.arange(wb.shape[1])] = wb
    return np.packbits(bits, axis=1, bitorder="little")


def _void_blocks(rgb):
    N = rgb.shape[0]
    out = np.zeros((N, 16), np.uint8)
    out[:, 0] = 0xFC
    out[:, 1] = 0xFD   # bit 8 of 0x1FC, HDR=0, bits 10..15 set (reserved + start of extents)
    out[:, 2:8] = 0xFF  # extents all ones = no extent
    c = rgb.astype(np.uint16) * 257
    for ch in range(3):
        out[:, 8 + 2 * ch] = c[:, ch] & 0xFF
        out[:, 9 + 2 * ch] = c[:, ch] >> 8
    out[:, 14] = 0xFF
    out[:, 15] = 0xFF
    return out


def encode_level(rgb, bw, bh, chunk=16384):
    """rgb: H x W x 3 uint8 -> (bytes, decoded H x W x 3 uint8 as the game will see it)."""
    H, W = rgb.shape[:2]
    bx, by = (W + bw - 1) // bw, (H + bh - 1) // bh
    pad = np.pad(rgb, ((0, by * bh - H), (0, bx * bw - W), (0, 0)), mode="edge")
    blocks = pad.reshape(by, bh, bx, bw, 3).transpose(0, 2, 1, 3, 4).reshape(-1, bw * bh, 3)
    out = np.zeros((blocks.shape[0], 16), np.uint8)
    dec_all = np.zeros(blocks.shape, np.uint8)
    cfgs = _configs(bw, bh)
    for s in range(0, blocks.shape[0], chunk):
        B = blocks[s:s + chunk]
        P = B.astype(np.float64)
        flat = (B == B[:, :1]).all((1, 2))
        best_sse = np.full(len(B), np.inf)
        best_blk = np.zeros((len(B), 16), np.uint8)
        best_dec = np.zeros(B.shape, np.int64)
        for cfg in cfgs:
            cise, gi, dec, sse = _encode_config(cfg, P)
            better = sse < best_sse
            if better.any():
                best_sse[better] = sse[better]
                best_blk[better] = _pack_blocks(cfg, cise[better], gi[better])
                best_dec[better] = dec[better]
        if flat.any():
            best_blk[flat] = _void_blocks(B[flat, 0])
            best_dec[flat] = B[flat]
        out[s:s + chunk] = best_blk
        dec_all[s:s + chunk] = best_dec
    dec = dec_all.reshape(by, bx, bh, bw, 3).transpose(0, 2, 1, 3, 4).reshape(by * bh, bx * bw, 3)[:H, :W]
    return out.tobytes(), dec


def _to_linear(x):
    x = x / 255.0
    return np.where(x <= 0.04045, x / 12.92, ((x + 0.055) / 1.055) ** 2.4)


def _to_srgb(x):
    x = np.clip(x, 0, 1)
    return np.clip(np.where(x <= 0.0031308, x * 12.92, 1.055 * x ** (1 / 2.4) - 0.055) * 255 + 0.5, 0, 255).astype(np.uint8)


def mip_chain(rgb, mips):
    """Mip levels, largest first (H x W x 3 uint8 each). Every level is made straight from the full
    picture with a Lanczos filter in linear light: sharper and cleaner than halving again and again."""
    from PIL import Image
    levels = [rgb]
    lin = _to_linear(rgb.astype(np.float64)).astype(np.float32)
    h, w = rgb.shape[:2]
    for _ in range(mips - 1):
        w, h = max(1, w // 2), max(1, h // 2)
        ch = [np.asarray(Image.fromarray(lin[..., c], "F").resize((w, h), Image.Resampling.LANCZOS)) for c in range(3)]
        levels.append(_to_srgb(np.stack(ch, -1)))
    return levels


def encode_texture(rgba, width, height, bw, bh, mips, background=(0, 0, 0)):
    """Full texture (all mips, largest first) for the given size/block/mip count.
    Alpha is flattened onto background: the lobby screens are opaque."""
    from PIL import Image
    im = Image.fromarray(np.ascontiguousarray(rgba, dtype=np.uint8), "RGBA" if rgba.shape[2] == 4 else "RGB")
    im = im.convert("RGBA")
    if im.size != (width, height):
        im = im.resize((width, height), Image.Resampling.LANCZOS)
    bg = Image.new("RGBA", im.size, tuple(background) + (255,))
    rgb = np.asarray(Image.alpha_composite(bg, im).convert("RGB"))
    data = bytearray()
    first = None
    for lvl in mip_chain(rgb, mips):
        b, dec = encode_level(lvl, bw, bh)
        data += b
        if first is None:
            first = dec
    if len(data) != chain_size(width, height, bw, bh, mips):
        raise ValueError("encoded size mismatch")
    return bytes(data), first
