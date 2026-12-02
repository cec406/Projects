"""The example rehearsal must perform real checks, including under python -O."""
import unittest

import rehearsal


class RehearsalTests(unittest.TestCase):
    def test_offline_and_replay_scenario(self):
        report = rehearsal.run()
        self.assertEqual(report["assets"], 3)
        self.assertEqual(report["queued_during_outage"], 27)
        self.assertEqual(report["pending_after_edge_restart"], 27)
        self.assertEqual(report["pending_after_recovery"], 0)
        self.assertEqual(report["unique_events_stored"], 36)
        self.assertEqual(report["lost_ack_replay"], "duplicate_acknowledged_once")

    def test_check_is_not_a_disabled_assert(self):
        with self.assertRaises(RuntimeError):
            rehearsal.require(False, "example")


if __name__ == "__main__":
    unittest.main()
