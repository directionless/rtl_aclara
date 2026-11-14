#!/usr/bin/env python3
"""Decode Aclara STAR MTU bursts from rtl_433 `-S all` captures (.cu8).

Usage: decode_cu8.py [--rate 250000] FILE.cu8 ...
Prints one JSON line per file. Standard library only.

What the captures of 2026-11-13 showed (see data/waterscan-f1, -f2):

  Radio   2-FSK, NRZ, roughly +/-2 kHz deviation, 7231.5 bit/s.
  Burst   ~5 ms bare carrier, 94 alternating preamble bits, 16-bit sync
          1101001010110100, body, CRC, then 28 bits of unknown purpose.
  CRC     CRC-16, poly 0x1021, init 0xFFFF, no final XOR, over the bits
          after the sync, in the order sent.
  Fields  Bytes are sent least significant bit first.

Body layout (byte offsets after the sync). Offsets 0-6 and the CRC are
verified on every frame; the rest is inferred from a few frames and marked so.

  0      flags (0x0a, sometimes 0x2a)
  1      0x41 = reading message (sent on F1), 0x21 = short message (F2, sent
         60 s after the F1 one)
  2      0x28 / 0x20 / 0x18 / 0x10 on reading messages with a 32 / 24 / 16 /
         8-bit reading, 0x40 on the short message. A reading message is 21
         bytes plus this divided by 8, CRC included
  3-6    MTU ID, little-endian (matches the ID printed on the label)
  reading message:
  7-10   when the reading was taken, as one big-endian number: 6 bits of year
         from 2000, 4 of month, 5 of day, 5 of hour, 12 zero bits. The clock
         looks like UTC, but is hours off on some meters. A few MTUs send
         no date: the first two bytes are zero and the last two are,
         little-endian, the seconds since the reading was taken (inferred)
  11     0x3c on most meters; 0x97 on a few, which keep some other schedule;
         0x00 once. Unknown
  12     unknown, 0xa0-0xbd, changes a little from message to message
  13     bit 6: 0 = first port, 1 = second port (sent 60 s after the first, on
         MTUs that have two registers). Bits 2-3: reading bytes minus one.
         Other bits set (seen once, 0x11): not a reading (inferred)
  14..   reading, little-endian (inferred: it rises between messages of the
         same meter by exactly the sum of the new usage values)
  last 6 eleven 4-bit usage values, one per hour up to the reading time,
         newest first, low nibble first; the twelfth nibble is always zero.
         Each message has six new values and repeats five (inferred)
  short message:
  7-10   first byte rises about one per 256 s; rest unknown
"""
import cmath
import datetime
import json
import math
import os
import re
import sys

BAUD = 7231.5
SYNC = "1101001010110100"
# (byte 1, byte 2) -> bytes after the sync, CRC included
LENGTHS = {(0x41, 0x28): 26, (0x41, 0x20): 25, (0x41, 0x18): 24, (0x41, 0x10): 23, (0x21, 0x40): 13}


def box(x, n):
    """Moving average over n samples."""
    s = sum(x[:n])
    out = [s / n]
    for k in range(n, len(x)):
        s += x[k] - x[k - n]
        out.append(s / n)
    return out


def fm(z, fs):
    """Instantaneous frequency in Hz."""
    return [cmath.phase(z[k] * z[k - 1].conjugate()) * fs / (2 * math.pi) for k in range(1, len(z))]


def find_burst(z, fs):
    """Longest stretch well above the noise floor, as (start, end) samples."""
    blk = int(fs / 2000)
    env = [math.sqrt(sum(abs(v) ** 2 for v in z[k:k + blk]) / blk) for k in range(0, len(z) - blk + 1, blk)]
    if not env:
        return None
    floor = sorted(env)[len(env) // 2]
    best, start = (0, 0), None
    for k, v in enumerate(env + [0]):
        if v > 1.6 * floor:
            if start is None:
                start = k
        elif start is not None:
            if k - start > best[1] - best[0]:
                best = (start, k)
            start = None
    if (best[1] - best[0]) * blk < 0.02 * fs:
        return None
    return best[0] * blk, best[1] * blk


def slice_bits(z, fs):
    """Burst samples -> bit string, or None."""
    lead = int(fs / 1000)  # 1 ms of noise kept before the burst
    # Carrier offset from the unmodulated lead-in.
    coarse = box(fm(z, fs), 17)
    seg = sorted(coarse[lead + int(.0015 * fs):lead + int(.005 * fs)])
    if not seg:
        return None
    car = seg[len(seg) // 2]
    # Channel filter: carrier to DC, two cascaded moving averages, then FM.
    w = -2 * math.pi * car / fs
    zz = [v * cmath.exp(1j * w * k) for k, v in enumerate(z)]
    n = max(3, int(fs / 16667))
    re_ = box(box([v.real for v in zz], n), n)
    im_ = box(box([v.imag for v in zz], n), n)
    x = box(fm([complex(r, i) for r, i in zip(re_, im_)], fs), 9)
    end = len(x) - lead - 60
    # Start of modulation, then the mid level and deviation from the preamble.
    st = next((k for k in range(2 * lead, end - 5) if abs(x[k]) > 1000 and abs(x[k + 5]) > 1000), None)
    if st is None:
        return None
    seg = sorted(x[st + 100:st + int(.01 * fs)])
    lo, hi = seg[len(seg) // 10], seg[len(seg) * 9 // 10]
    mid, dev = (lo + hi) / 2, (hi - lo) / 2
    x = [v - mid for v in x]
    # Edges with hysteresis, then a straight-line fit for the bit clock.
    edges, state, h = [], None, dev / 4
    for k in range(st - 40, end):
        if state is None:
            state = 1 if x[k] > h else 0 if x[k] < -h else None
        elif (state and x[k] < -h) or (not state and x[k] > h):
            j = k
            while (x[j] < 0) == (x[k] < 0):
                j -= 1
            edges.append(j + x[j] / (x[j] - x[j + 1]))
            state = 1 - state
    if len(edges) < 40:
        return None
    t = fs / BAUD
    idx = [0]
    for k in range(1, len(edges)):
        idx.append(idx[-1] + max(1, round((edges[k] - edges[k - 1]) / t)))
    cnt, si, se = len(idx), sum(idx), sum(edges)
    sii, sie = sum(v * v for v in idx), sum(v * e for v, e in zip(idx, edges))
    t = (cnt * sie - si * se) / (cnt * sii - si * si)
    t0 = (se - t * si) / cnt
    bits, k = [], 0
    while round(t0 + (k + .5) * t) < end:
        bits.append("1" if x[round(t0 + (k + .5) * t)] > 0 else "0")
        k += 1
    return "".join(bits), car


def crc16(bits):
    crc = 0xFFFF
    for ch in bits:
        top = ((crc >> 15) & 1) ^ int(ch)
        crc = (crc << 1) & 0xFFFF
        if top:
            crc ^= 0x1021
    return crc


def meter_time(b):
    """Bytes 7-10 -> ISO date and hour, or None when they aren't one."""
    v = int.from_bytes(bytes(b), "big")
    if v & 0xfff:
        return None
    try:
        t = datetime.datetime(2000 + (v >> 26), (v >> 22) & 15, (v >> 17) & 31, (v >> 12) & 31)
    except ValueError:
        return None
    return t.strftime("%Y-%m-%dT%H:%M:%SZ")


def reading_width(by):
    """Bytes of reading in a 0x41 message, or 0 when it isn't laid out as one."""
    if len(by) < 21 or by[13] & 0xb3:
        return 0
    width = (by[13] >> 2 & 3) + 1
    return width if width == len(by) - 20 else 0


def parse(bits):
    """Bit string -> dict of fields, or None when there is no sync."""
    m = re.search("(?:01){16,}" + SYNC, bits) or re.search("(?:10){16,}" + SYNC[1:], bits)
    if not m:
        return None
    body = bits[m.end():]
    raw = [int(body[k:k + 8][::-1], 2) for k in range(0, len(body) - 7, 8)]
    if len(raw) < 9:
        return None
    n = LENGTHS.get((raw[1], raw[2]))
    out = {"known_type": n is not None}
    if n is None:  # unknown message type: take the first length whose CRC fits
        n = next((k for k in range(9, len(raw) + 1) if crc16(body[:8 * k]) == 0), len(raw))
    out["crc_ok"] = len(raw) >= n and crc16(body[:8 * n]) == 0
    by = raw[:n - 2]
    out["hex"] = bytes(by).hex()
    out["mtu_id"] = int.from_bytes(bytes(by[3:7]), "little")
    width = reading_width(by)
    if by[1] == 0x41 and width:
        out["message"] = "reading"
        out["reading"] = int.from_bytes(bytes(by[14:14 + width]), "little")
        out["reading_bits"] = 8 * width
        out["port"] = 1 + (by[13] >> 6 & 1)
        if meter_time(by[7:11]):
            out["meter_time"] = meter_time(by[7:11])
        elif by[7] == 0 and by[8] == 0:
            out["meter_age_s"] = by[9] | by[10] << 8
        out["usage_newest_first"] = [v for b in by[-6:] for v in (b & 15, b >> 4)][:11]
        out["flags"] = "%02x %02x %02x" % (by[0], by[12], by[13])
    elif by[1] == 0x21:
        out["message"] = "short"
    else:
        out["message"] = "unknown"
    return out


def decode(path, fs):
    b = open(path, "rb").read()
    z = [complex(b[k] - 127.5, b[k + 1] - 127.5) for k in range(0, len(b) - 1, 2)]
    span = find_burst(z, fs)
    if not span:
        return {"error": "no burst"}
    lead = int(fs / 1000)
    res = slice_bits(z[max(0, span[0] - lead):span[1] + lead], fs)
    if not res:
        return {"error": "no modulation"}
    bits, car = res
    out = parse(bits) or {"error": "no sync"}
    out["offset_hz"] = round(car)
    out["burst_ms"] = round((span[1] - span[0]) * 1000 / fs, 1)
    return out


def main(argv):
    fs = 250000.0
    if argv[:1] == ["--rate"]:
        fs, argv = float(argv[1]), argv[2:]
    for path in argv:
        out = {"file": os.path.basename(path)}
        out.update(decode(path, fs))
        print(json.dumps(out))


if __name__ == "__main__":
    main(sys.argv[1:])
