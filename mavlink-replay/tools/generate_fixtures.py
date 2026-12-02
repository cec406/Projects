#!/usr/bin/env python3
"""Generate deterministic, entirely fictional MAVLink v2 test streams."""
from pathlib import Path
import struct

OUT = Path(__file__).resolve().parents[1] / 'fixtures'
OUT.mkdir(exist_ok=True)


def x25(data):
    crc = 0xffff
    for byte in data:
        tmp = byte ^ (crc & 255)
        tmp ^= (tmp << 4) & 255
        crc = ((crc >> 8) ^ (tmp << 8) ^ (tmp << 3) ^ (tmp >> 4)) & 65535
    return crc


def frame(msgid, extra, payload, seq, sys=1, comp=1, signature=None):
    payload = payload.rstrip(b'\0') or b'\0'
    header = bytes((len(payload), bool(signature), 0, seq, sys, comp,
                    msgid & 255, (msgid >> 8) & 255, (msgid >> 16) & 255))
    checksum = struct.pack('<H', x25(header + payload + bytes([extra])))
    return b'\xfd' + header + payload + checksum + (signature or b'')


hb = lambda seq, sys=1, comp=1: frame(0, 50, struct.pack('<IBBBBB', 42, 2, 3, 81, 4, 3), seq, sys, comp)
gps = frame(24, 24, struct.pack('<QiiiHHHHBBiIIIIH', 1234000, 374000000, -1220000000, 123450, 80, 90, 250, 12345, 3, 12, 124000, 100, 200, 300, 400, 1234), 1)
att = frame(30, 39, struct.pack('<Iffffff', 1400, .1, -.2, .3, .01, .02, .03), 2)
pos = frame(33, 104, struct.pack('<IiiiihhhH', 1500, 374000100, -1220000100, 123500, 5000, 100, -50, 0, 9000), 3)
valid = hb(0) + gps + att + pos
bad = bytearray(hb(1)); bad[-1] ^= 0x80
fixtures = {
    'valid.bin': valid,
    'fragmented-read.bin': valid,  # same stream: exercise with --chunk-size 1
    'corrupt-crc.bin': hb(0) + bytes(bad) + hb(2),
    'sequence-gap.bin': hb(254) + hb(1) + hb(2, 2, 1) + hb(1),
    'unknown.bin': hb(0) + frame(0x12345, 77, b'\x01\x02\x03', 1) + hb(2),
    'truncated.bin': hb(0) + gps[:-5],
    'signature-present.bin': frame(0, 50, struct.pack('<IBBBBB', 42, 2, 3, 81, 4, 3), 0, signature=bytes(range(13))),
    'noise-resync.bin': b'\x00\xffgarbage' + bytes(bad) + hb(2),
}
for name, data in fixtures.items():
    (OUT / name).write_bytes(data)
    print(f'{name}: {len(data)} bytes')
