#!/usr/bin/env python3
"""CLI integration checks; standard-library-only, scratch files stay in build dir."""
import json
import os
from pathlib import Path
import struct
import subprocess
import sys
import tempfile

exe, fixtures, scratch = map(os.fsencode, sys.argv[1:])

def run(*args, **kwargs):
    return subprocess.run([exe, *map(os.fsencode, args)], stdout=subprocess.PIPE,
                          stderr=subprocess.PIPE, **kwargs)

def x25(data):
    crc = 0xffff
    for byte in data:
        t = byte ^ (crc & 255)
        t ^= (t << 4) & 255
        crc = ((crc >> 8) ^ (t << 8) ^ (t << 3) ^ (t >> 4)) & 65535
    return crc

valid = os.path.join(fixtures, b'valid.bin')
r = run(valid, '--format', 'json', '--messages', '--chunk-size', '1')
assert r.returncode == 0, r.stderr
report = json.loads(r.stdout)
assert report['totals']['decoded_messages'] == 4
assert [m['message_id'] for m in report['messages']] == [0, 24, 30, 33]
assert report['messages'][1]['fields']['longitude_deg_e7'] == -1220000000
assert report['signature_verification_implemented'] is False
assert run(os.path.join(fixtures, b'corrupt-crc.bin'), '--strict').returncode == 2
assert run(valid, '--strict').returncode == 0
for flag, value in [('--udp-send', '127.0.0.1:12345'), ('--chunk-size', '4096'),
                    ('--rate-hz', '1'), ('--real-time', None)]:
    r = run('udp-listen', '127.0.0.1:0', flag, *([value] if value else []))
    assert r.returncode == 1 and b'replay-only' in r.stderr, (flag, r.stderr)
for flag, value in [('--timeout-ms', '5000'), ('--max-packets', '1')]:
    r = run('replay', valid, flag, value)
    assert r.returncode == 1 and b'udp-listen-only' in r.stderr, (flag, r.stderr)
assert run(valid, '--rate-hz', '1', '--real-time').returncode == 1
if os.path.exists('/dev/full'):
    for args in [(valid, '--format', 'json'), (valid, '--strict'), ('--help',), ('--version',)]:
        with open('/dev/full', 'wb') as sink:
            r = subprocess.run([exe, *map(os.fsencode, args)], stdout=sink, stderr=subprocess.PIPE)
        assert r.returncode == 1 and b'failed to write' in r.stderr, (args, r.stderr)

with tempfile.TemporaryDirectory(dir=os.fsdecode(scratch)) as d:
    # Byte-oriented names need not be UTF-8. JSON output must still decode as UTF-8.
    path = os.fsencode(d) + b'/invalid-\xff-\xc3\xa9.bin'
    with open(path, 'wb') as f:
        f.write(Path(os.fsdecode(valid)).read_bytes())
    r = run(path, '--format', 'json')
    assert r.returncode == 0, r.stderr
    decoded = json.loads(r.stdout.decode('utf-8'))
    assert decoded['input'].endswith('invalid-\u00ff-\u00c3\u00a9.bin')
    assert b'\\u00ff' in r.stdout

    # Floating point output must round-trip float32 bits, including subnormals.
    attitude = bytearray(bytes.fromhex('fd1c00000905071e000078050000cdcccc3dcdcc4cbe9a99993e0ad7233c0ad7a33c8fc2f53c9366'))
    for bits in (0x3f800001, 0x00800001, 0x00000001, 0x7f7fffff, 0xbf800001):
        attitude[14:18] = struct.pack('<I', bits)
        attitude[-2:] = struct.pack('<H', x25(attitude[1:-2] + bytes([39])))
        with open(path, 'wb') as f:
            f.write(attitude)
        r = run(path, '--format', 'json', '--messages')
        assert r.returncode == 0, r.stderr
        value = json.loads(r.stdout)['messages'][0]['fields']['roll_rad']
        assert struct.unpack('<I', struct.pack('<f', value))[0] == bits, (bits, value)
    for bits in (0x7f800000, 0xff800000, 0x7fc00000):
        attitude[14:18] = struct.pack('<I', bits)
        attitude[-2:] = struct.pack('<H', x25(attitude[1:-2] + bytes([39])))
        with open(path, 'wb') as f:
            f.write(attitude)
        r = run(path, '--format', 'json', '--messages')
        assert json.loads(r.stdout)['messages'][0]['fields']['roll_rad'] is None
print('PASS CLI/JSON integration (mode validation, stdout errors, UTF-8, float32)')
