#!/usr/bin/env python3
"""Optional independent reference vector reproduction; requires pymavlink 2.4.50.

This is a development-only cross-check, not a runtime dependency. All values
are synthetic. Tests embed the resulting bytes and do not import pymavlink.
"""
from pymavlink.dialects.v20 import common as mav

heartbeat = mav.MAVLink(None, srcSystem=1, srcComponent=1)
print('heartbeat', mav.MAVLink_heartbeat_message(2, 3, 81, 42, 4, 3).pack(heartbeat).hex())
other = mav.MAVLink(None, srcSystem=5, srcComponent=7)
other.seq = 9
print('attitude', mav.MAVLink_attitude_message(1400, .1, -.2, .3, .01, .02, .03).pack(other).hex())
other.seq = 10
print('global_position_int', mav.MAVLink_global_position_int_message(
    1500, 374000100, -1220000100, 123500, 5000, 100, -50, 0, 9000).pack(other).hex())
other.seq = 11
print('gps_raw_int', mav.MAVLink_gps_raw_int_message(
    1234000, 3, 374000000, -1220000000, 123450, 80, 90, 250, 12345, 12,
    124000, 100, 200, 300, 400, 1234).pack(other).hex())
