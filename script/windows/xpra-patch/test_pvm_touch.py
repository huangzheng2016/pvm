import unittest

import pvm_touch
from pvm_touch import NativeTouchForwarder, TouchController


class FakeClock:
    def __init__(self):
        self.now = 10.0
        self._next_id = 1
        self._timers = {}  # tid -> (fire_at_s, interval_ms, fn)

    def __call__(self):
        return self.now

    def schedule(self, delay_ms, fn):
        tid = self._next_id
        self._next_id += 1
        self._timers[tid] = (self.now + delay_ms / 1000.0, delay_ms, fn)
        return tid

    def cancel(self, tid):
        self._timers.pop(tid, None)

    def advance(self, seconds):
        target = self.now + seconds
        while True:
            due = [
                (fire_at, tid, interval_ms, fn)
                for tid, (fire_at, interval_ms, fn) in self._timers.items()
                if fire_at <= target + 1e-9
            ]
            if not due:
                break
            due.sort(key=lambda item: (item[0], item[1]))
            fire_at, tid, interval_ms, fn = due[0]
            self.now = fire_at
            self._timers.pop(tid, None)
            keep = fn()
            if keep:
                self._timers[tid] = (self.now + interval_ms / 1000.0, interval_ms, fn)
        self.now = target


class TouchHarness:
    def __init__(self, mode="scroll", dpi_scale=1.0):
        self.clock = FakeClock()
        self.events = []
        self.taps = []
        self.ctl = TouchController(
            mode=mode,
            dpi_scale=dpi_scale,
            double_click_time=0.5,
            double_click_dist=16.0,
            send_click=lambda b, x, y: self.events.append(("click", b, x, y)),
            send_button=lambda b, p, x, y, c: self.events.append(("btn", b, p, x, y, c)),
            send_motion=lambda x, y, b1: self.events.append(("move", x, y, b1)),
            on_touch_tap=lambda t: self.taps.append(t),
            schedule_timer=self.clock.schedule,
            cancel_timer=self.clock.cancel,
            clock=self.clock,
        )

    def down(self, pid, x, y):
        return self.ctl.on_pointer_down(pid, x, y, self.clock.now)

    def move(self, pid, x, y):
        return self.ctl.on_pointer_update(pid, x, y, self.clock.now)

    def up(self, pid, x, y):
        return self.ctl.on_pointer_up(pid, x, y, self.clock.now)

    def wheel_buttons(self):
        return [(e[1], e[5]) for e in self.events if e[0] == "btn" and e[2] is True and e[1] in (4, 5, 6, 7)]


class TestTouchController(unittest.TestCase):
    def test_single_tap_emits_left_click_and_tap_callback(self):
        h = TouchHarness()
        self.assertEqual(h.down(1, 100, 200), 0)
        h.clock.advance(0.08)
        self.assertEqual(h.up(1, 103, 202), 0)
        self.assertEqual(h.events, [("click", 1, 100, 200)])
        self.assertEqual(len(h.taps), 1)

    def test_double_tap_snaps_to_first_tap_coords(self):
        h = TouchHarness()
        h.down(1, 100, 200)
        h.clock.advance(0.05)
        h.up(1, 100, 200)

        h.clock.advance(0.20)
        h.down(2, 108, 206)
        h.clock.advance(0.05)
        h.up(2, 109, 207)

        self.assertEqual(h.events, [("click", 1, 100, 200), ("click", 1, 100, 200)])

    def test_immediate_pan_scrolls_naturally_and_coasts(self):
        h = TouchHarness()
        h.down(1, 200, 300)
        h.clock.advance(0.02)
        h.move(1, 200, 250)  # -50px (finger up -> scroll down = button 5)
        h.clock.advance(0.02)
        h.move(1, 200, 150)  # -100px more
        self.assertFalse(any(e[0] == "btn" and e[1] == 1 for e in h.events))
        self.assertTrue(all(b == 5 and not c for b, c in h.wheel_buttons()))
        before_coast = len(h.wheel_buttons())
        h.up(1, 200, 150)
        h.clock.advance(0.8)
        after_coast = len(h.wheel_buttons())
        self.assertGreater(after_coast, before_coast)

        # Horizontal right-to-left pan -> button 7
        h2 = TouchHarness()
        h2.down(1, 300, 200)
        h2.clock.advance(0.02)
        h2.move(1, 200, 200)
        self.assertTrue(all(b == 7 and not c for b, c in h2.wheel_buttons()))

        # Downward pan -> button 4
        h3 = TouchHarness()
        h3.down(1, 200, 200)
        h3.clock.advance(0.02)
        h3.move(1, 200, 300)
        self.assertTrue(all(b == 4 and not c for b, c in h3.wheel_buttons()))

    def test_tap_stops_coast_without_clicking_and_drag_resumes_pan(self):
        h = TouchHarness()
        h.down(1, 200, 400)
        h.clock.advance(0.02)
        h.move(1, 200, 250)
        h.up(1, 200, 250)
        h.clock.advance(0.05)

        clicks_before = [e for e in h.events if e[0] == "click"]
        h.down(2, 200, 250)  # stops coasting
        wheels_at_stop = len(h.wheel_buttons())
        h.clock.advance(0.05)
        h.up(2, 200, 250)
        h.clock.advance(0.5)
        self.assertEqual(len(h.wheel_buttons()), wheels_at_stop)
        self.assertEqual([e for e in h.events if e[0] == "click"], clicks_before)
        self.assertEqual(len(h.taps), 0)

    def test_short_hold_then_move_enters_drag_and_cancels_right_click(self):
        h = TouchHarness()
        h.down(1, 100, 100)
        h.clock.advance(0.28)
        h.move(1, 140, 100)
        h.clock.advance(0.40)  # past 550ms; right-click must NOT fire
        h.move(1, 180, 100)
        h.up(1, 180, 100)
        self.assertEqual(
            h.events,
            [
                ("btn", 1, True, 100, 100, False),
                ("move", 140, 100, True),
                ("move", 180, 100, True),
                ("btn", 1, False, 180, 100, False),
            ],
        )

    def test_double_tap_hold_enters_drag_immediately(self):
        h = TouchHarness()
        h.down(1, 100, 100)
        h.clock.advance(0.04)
        h.up(1, 100, 100)
        h.events.clear()

        h.clock.advance(0.15)
        h.down(2, 103, 102)
        h.clock.advance(0.03)
        h.move(2, 160, 102)
        h.up(2, 160, 102)
        self.assertEqual(
            h.events,
            [
                ("btn", 1, True, 100, 100, False),
                ("move", 160, 102, True),
                ("btn", 1, False, 160, 102, False),
            ],
        )

    def test_long_stationary_hold_fires_right_click_at_550ms(self):
        h = TouchHarness()
        h.down(1, 150, 150)
        h.clock.advance(0.54)
        self.assertEqual(h.events, [])
        h.clock.advance(0.02)
        self.assertEqual(h.events, [("click", 3, 150, 150)])
        h.up(1, 150, 150)
        self.assertEqual(h.events, [("click", 3, 150, 150)])

    def test_two_finger_tap_right_clicks_at_midpoint(self):
        h = TouchHarness()
        h.down(1, 100, 200)
        h.clock.advance(0.02)
        h.down(2, 160, 200)
        h.clock.advance(0.08)
        h.up(2, 160, 200)
        h.up(1, 100, 200)
        self.assertEqual(h.events, [("click", 3, 130.0, 200.0)])

    def test_two_finger_pinch_emits_ctrl_wheel(self):
        h = TouchHarness()
        h.down(1, 100, 200)
        h.down(2, 200, 200)
        h.clock.advance(0.02)
        h.move(1, 70, 200)
        h.move(2, 230, 200)  # spread -> zoom in (button 4 + ctrl)
        self.assertTrue(any(b == 4 and c is True for b, c in h.wheel_buttons()))
        h.move(1, 120, 200)
        h.move(2, 180, 200)  # pinch -> zoom out (button 5 + ctrl)
        self.assertTrue(any(b == 5 and c is True for b, c in h.wheel_buttons()))
        h.up(1, 120, 200)
        h.up(2, 180, 200)
        self.assertFalse(any(e[0] == "click" for e in h.events))

    def test_capture_changed_releases_drag_and_modes_mouse_off(self):
        h = TouchHarness()
        h.down(1, 50, 50)
        h.clock.advance(0.30)
        h.move(1, 90, 50)
        h.ctl.on_capture_changed(1, h.clock.now)
        self.assertEqual(h.events[-1], ("btn", 1, False, 90, 50, False))

        hm = TouchHarness(mode="mouse")
        self.assertIsNone(hm.down(1, 10, 10))
        self.assertIsNone(hm.move(1, 30, 30))
        self.assertIsNone(hm.up(1, 30, 30))
        self.assertEqual(hm.events, [])

        ho = TouchHarness(mode="off")
        self.assertEqual(ho.down(1, 10, 10), 0)
        self.assertEqual(ho.move(1, 30, 30), 0)
        self.assertEqual(ho.up(1, 30, 30), 0)
        self.assertEqual(ho.events, [])


class TestNativeTouchForwarder(unittest.TestCase):
    def _make(self, mode="scroll", dpi_scale=1.0, double_click_time=0.5, double_click_dist=16.0):
        clock = FakeClock()
        sent = []
        taps = []
        fwd = NativeTouchForwarder(
            mode=mode,
            dpi_scale=dpi_scale,
            double_click_time=double_click_time,
            double_click_dist=double_click_dist,
            send_touch=lambda op, pid, x, y, tap: sent.append((op, pid, x, y, tap)),
            on_touch_tap=lambda t: taps.append(t),
            clock=clock,
        )
        return clock, sent, taps, fwd

    def test_forwards_tap_suppressing_subslop_updates_and_snaps_end(self):
        clock, sent, taps, fwd = self._make()
        self.assertEqual(fwd.on_pointer_down(7, 100, 200, clock.now), 0)
        clock.advance(0.08)
        self.assertEqual(fwd.on_pointer_update(7, 103, 202, clock.now), 0)
        clock.advance(0.05)
        self.assertEqual(fwd.on_pointer_up(7, 104, 203, clock.now), 0)
        # Sub-slop op=2 jitter is suppressed and op=3 snaps to initial (100, 200)
        self.assertEqual(
            sent,
            [
                (1, 7, 100, 200, False),
                (3, 7, 100, 200, True),
            ],
        )
        self.assertEqual(len(taps), 1)

    def test_vertical_breakout_zeroes_horizontal_offset_first(self):
        clock, sent, taps, fwd = self._make(dpi_scale=1.0)
        fwd.on_pointer_down(1, 200, 400, clock.now)
        # Sub-slop roll (dx=6, dy=-4) suppressed
        fwd.on_pointer_update(1, 206, 396, clock.now)
        # Diagonal-vertical breakout (dx=9, dy=-12 -> |dy| >= 0.75 * |dx|)
        fwd.on_pointer_update(1, 209, 388, clock.now)
        # Subsequent update streams exact 1:1 coords
        fwd.on_pointer_update(1, 212, 360, clock.now)
        fwd.on_pointer_up(1, 212, 360, clock.now)
        self.assertEqual(
            sent,
            [
                (1, 1, 200, 400, False),
                (2, 1, 200, 388, False),
                (2, 1, 212, 360, False),
                (3, 1, 212, 360, False),
            ],
        )
        self.assertEqual(taps, [])

        # Horizontal drag streams real (x, y) immediately on breakout
        clock2, sent2, _taps2, fwd2 = self._make(dpi_scale=1.0)
        fwd2.on_pointer_down(2, 200, 400, clock2.now)
        fwd2.on_pointer_update(2, 220, 404, clock2.now)
        fwd2.on_pointer_up(2, 220, 404, clock2.now)
        self.assertEqual(
            sent2,
            [
                (1, 2, 200, 400, False),
                (2, 2, 220, 404, False),
                (3, 2, 220, 404, False),
            ],
        )

    def test_double_tap_snaps_within_window_and_unsnaps_on_drag(self):
        clock, sent, _taps, fwd = self._make(dpi_scale=1.5, double_click_time=0.5, double_click_dist=16.0)
        fwd.on_pointer_down(1, 100, 200, clock.now)
        clock.advance(0.05)
        fwd.on_pointer_up(1, 102, 201, clock.now)
        sent.clear()

        # Second tap 20px away (< 24*1.5=36px) snaps to (100, 200)
        clock.advance(0.20)
        fwd.on_pointer_down(2, 116, 212, clock.now)
        clock.advance(0.05)
        fwd.on_pointer_up(2, 118, 213, clock.now)
        self.assertEqual(
            sent,
            [
                (1, 2, 100, 200, False),
                (3, 2, 100, 200, True),
            ],
        )
        sent.clear()

        # Drag starting near previous tap unsnaps to real coords on lift
        clock.advance(0.15)
        fwd.on_pointer_down(3, 108, 205, clock.now)
        clock.advance(0.04)
        fwd.on_pointer_update(3, 150, 205, clock.now)
        fwd.on_pointer_up(3, 160, 205, clock.now)
        self.assertEqual(
            sent,
            [
                (1, 3, 100, 200, False),
                (2, 3, 150, 205, False),
                (3, 3, 160, 205, False),
            ],
        )

    def test_drag_and_long_press_and_multitouch_are_not_taps(self):
        # Drag past slop
        clock, sent, taps, fwd = self._make()
        fwd.on_pointer_down(1, 100, 100, clock.now)
        clock.advance(0.05)
        fwd.on_pointer_update(1, 130, 100, clock.now)
        clock.advance(0.05)
        fwd.on_pointer_up(1, 130, 100, clock.now)
        self.assertEqual(sent[-1], (3, 1, 130, 100, False))
        self.assertEqual(taps, [])

        # Stationary hold past 350 ms
        clock, sent, taps, fwd = self._make()
        fwd.on_pointer_down(2, 100, 100, clock.now)
        clock.advance(0.45)
        fwd.on_pointer_up(2, 100, 100, clock.now)
        self.assertEqual(sent[-1], (3, 2, 100, 100, False))
        self.assertEqual(taps, [])

        # Two simultaneous contacts suppress tap on both
        clock, sent, taps, fwd = self._make()
        fwd.on_pointer_down(1, 100, 100, clock.now)
        fwd.on_pointer_down(2, 200, 100, clock.now)
        clock.advance(0.05)
        fwd.on_pointer_up(2, 200, 100, clock.now)
        fwd.on_pointer_up(1, 100, 100, clock.now)
        self.assertTrue(all(item[4] is False for item in sent))
        self.assertEqual(taps, [])

    def test_release_active_emits_touch_end_without_global_reset(self):
        clock, sent, _taps, fwd = self._make()
        fwd.on_pointer_down(1, 10, 20, clock.now)
        fwd.on_pointer_update(1, 30, 40, clock.now)
        fwd.on_pointer_down(2, 50, 60, clock.now)
        sent.clear()
        fwd.release_active()
        self.assertEqual(
            sent,
            [
                (3, 1, 30, 40, False),
                (3, 2, 50, 60, False),
            ],
        )
        # No global reset (op=4) and second call is a no-op
        self.assertTrue(all(item[0] != 4 for item in sent))
        sent.clear()
        fwd.release_active()
        self.assertEqual(sent, [])

    def test_capture_changed_emits_reset_and_modes_mouse_off(self):
        clock, sent, _taps, fwd = self._make()
        fwd.on_pointer_down(1, 50, 50, clock.now)
        self.assertEqual(fwd.on_capture_changed(1, clock.now), 0)
        self.assertEqual(sent[-1], (4, 0, 0.0, 0.0, False))
        # Calling reset again with no active contacts is a no-op
        fwd.reset()
        self.assertEqual(len(sent), 2)

        _c, sent_m, _t, fm = self._make(mode="mouse")
        self.assertIsNone(fm.on_pointer_down(1, 10, 10))
        self.assertIsNone(fm.on_pointer_update(1, 20, 20))
        self.assertIsNone(fm.on_pointer_up(1, 20, 20))
        self.assertEqual(sent_m, [])

        _c, sent_o, _t, fo = self._make(mode="off")
        self.assertEqual(fo.on_pointer_down(1, 10, 10), 0)
        self.assertEqual(fo.on_pointer_update(1, 20, 20), 0)
        self.assertEqual(fo.on_pointer_up(1, 20, 20), 0)
        self.assertEqual(sent_o, [])


class CapabilityAndPacketTests(unittest.TestCase):
    def test_capability_hook_records_pvm_touch_without_server_capabilities(self):
        class FakeTypeDict:
            def __init__(self, data):
                self._data = data

            def boolget(self, key, default=False):
                return bool(self._data.get(key, default))

        class FakeClient:
            def parse_server_capabilities(self, _c):
                # Xpra 6.5.5 discards c without storing self.server_capabilities
                return True

        self.assertTrue(pvm_touch.install_client_capability_hook(FakeClient))
        # Idempotent double-hook
        self.assertFalse(pvm_touch.install_client_capability_hook(FakeClient))

        c_true = FakeClient()
        self.assertTrue(c_true.parse_server_capabilities(FakeTypeDict({"pvm.touch": True})))
        self.assertFalse(hasattr(c_true, "server_capabilities"))
        self.assertTrue(pvm_touch.client_has_native_touch(c_true))

        c_false = FakeClient()
        self.assertTrue(c_false.parse_server_capabilities(FakeTypeDict({"pvm.touch": False})))
        self.assertFalse(pvm_touch.client_has_native_touch(c_false))

        c_fallback = type("OldClient", (), {"server_capabilities": FakeTypeDict({"pvm.touch": True})})()
        self.assertTrue(pvm_touch.client_has_native_touch(c_fallback))
        self.assertFalse(pvm_touch.client_has_native_touch(None))

    def test_send_touch_packet_unpacks_positional_args(self):
        received = []

        class FakePointerClient:
            def send_positional(self, packet_type, *parts):
                if not isinstance(packet_type, str):
                    raise TypeError("packet type is not a string: %s" % type(packet_type))
                received.append((packet_type, parts))

        pkt = ["pvm-touch", 1, 7, 100, 12345, 67890, 0]
        pvm_touch.send_touch_packet(FakePointerClient(), pkt)
        self.assertEqual(received, [("pvm-touch", (1, 7, 100, 12345, 67890, 0))])

    def test_is_touch_synthesized_mouse(self):
        fn = pvm_touch.is_touch_synthesized_mouse
        # MI_WP_SIGNATURE | 0x80 (PT_TOUCH) matches mouse move and button messages
        self.assertTrue(fn(pvm_touch.WM_MOUSEMOVE, 0xFF515780, 0, 10.0, 0.0))
        self.assertTrue(fn(pvm_touch.WM_LBUTTONDOWN, 0xFF515785, 0, 10.0, 0.0))
        # PT_PEN signature (0xFF515700..0xFF51577F) does not match touch signature
        self.assertFalse(fn(pvm_touch.WM_MOUSEMOVE, 0xFF515701, 0, 10.0, 0.0))
        self.assertFalse(fn(pvm_touch.WM_LBUTTONDOWN, 0xFF515701, 0, 10.0, 0.0))
        # Untagged WM_MOUSEMOVE suppressed during active touch or within 0.40s cooldown
        self.assertTrue(fn(pvm_touch.WM_MOUSEMOVE, 0, 1, 10.0, 0.0))
        self.assertTrue(fn(pvm_touch.WM_MOUSEMOVE, 0, 0, 10.2, 10.0))
        self.assertFalse(fn(pvm_touch.WM_MOUSEMOVE, 0, 0, 10.45, 10.0))
        # Untagged mouse clicks are never suppressed, even inside cooldown
        self.assertFalse(fn(pvm_touch.WM_LBUTTONDOWN, 0, 0, 10.1, 10.0))
        self.assertFalse(fn(pvm_touch.WM_RBUTTONDOWN, 0, 0, 10.1, 10.0))


class PopupZOrderAndWorkareaClampTests(unittest.TestCase):
    def test_popup_zorder_foreground_owner_demotes_topmost(self):
        # Invisible helper windows and topmost OS windows above a foreground PVM window
        chain = [
            (0x1100, False, False, False),  # invisible IME helper
            (0x1200, True, True, False),    # OS topmost overlay
        ]
        ins, demote = pvm_touch.compute_popup_insert_after(
            popup_hwnd=0x9001,
            anchor_hwnd=0x1000,
            z_above_chain=chain,
            popup_is_topmost=True,
            owner_keep_above=False,
        )
        self.assertEqual((ins, demote), (pvm_touch.HWND_NOTOPMOST, False))

        ins2, demote2 = pvm_touch.compute_popup_insert_after(
            popup_hwnd=0x9001,
            anchor_hwnd=0x1000,
            z_above_chain=chain,
            popup_is_topmost=False,
            owner_keep_above=False,
        )
        self.assertEqual((ins2, demote2), (pvm_touch.HWND_TOP, False))

    def test_popup_zorder_covered_owner_stays_below_covering_host_window(self):
        # Parent OR menu (belongs_to_owner=True) and invisible window below covering host app 0x2200
        chain = [
            (0x9000, True, False, True),    # parent OR menu of same PVM window
            (0x2100, False, False, False),  # invisible helper
            (0x2200, True, False, False),   # covering host app window (e.g. Notepad)
            (0x2300, True, False, False),   # even higher host window
        ]
        ins, demote = pvm_touch.compute_popup_insert_after(
            popup_hwnd=0x9001,
            anchor_hwnd=0x1000,
            z_above_chain=chain,
            popup_is_topmost=True,
            owner_keep_above=False,
        )
        self.assertEqual((ins, demote), (0x2200, True))

        # rewrite_popup_windowpos blocks GDK-Win32 HWND_TOPMOST (64-bit unsigned) and HWND_TOP
        new_ins, new_flags = pvm_touch.rewrite_popup_windowpos(
            0xFFFFFFFFFFFFFFFF,
            pvm_touch.SWP_NOMOVE | pvm_touch.SWP_NOSIZE,
            target_insert_after=0x2200,
            popup_is_topmost=False,
            owner_keep_above=False,
        )
        self.assertEqual(new_ins, 0x2200)
        self.assertTrue(bool(new_flags & pvm_touch.SWP_NOACTIVATE))
        self.assertTrue(bool(new_flags & pvm_touch.SWP_NOOWNERZORDER))

        new_ins_top, _ = pvm_touch.rewrite_popup_windowpos(
            pvm_touch.HWND_TOP,
            0,
            target_insert_after=0x2200,
            popup_is_topmost=False,
            owner_keep_above=False,
        )
        self.assertEqual(new_ins_top, 0x2200)

        # SWP_NOZORDER leaves hwndInsertAfter untouched while adding SWP_NOACTIVATE
        noz_ins, noz_flags = pvm_touch.rewrite_popup_windowpos(
            0,
            pvm_touch.SWP_NOZORDER,
            target_insert_after=0x2200,
            popup_is_topmost=False,
            owner_keep_above=False,
        )
        self.assertEqual(noz_ins, 0)
        self.assertTrue(bool(noz_flags & pvm_touch.SWP_NOACTIVATE))

    def test_popup_zorder_preserves_topmost_when_owner_keep_above(self):
        ins, demote = pvm_touch.compute_popup_insert_after(
            popup_hwnd=0x9001,
            anchor_hwnd=0x1000,
            z_above_chain=[(0x2200, True, False, False)],
            popup_is_topmost=True,
            owner_keep_above=True,
        )
        self.assertEqual((ins, demote), (pvm_touch.HWND_TOPMOST, False))

    def test_is_window_auto_clampable(self):
        fn = pvm_touch.is_window_auto_clampable
        self.assertTrue(fn())
        self.assertTrue(fn(size_constraints={"minimum-size": (400, 300), "maximum-size": (4096, 4096)}))
        self.assertFalse(fn(is_or=True))
        self.assertFalse(fn(is_tray=True))
        self.assertFalse(fn(fullscreen=True))
        self.assertFalse(fn(maximized=True))
        self.assertFalse(fn(iconified=True))
        self.assertFalse(fn(gtk_resizable=False))
        self.assertFalse(fn(metadata={"resizable": False}))
        self.assertFalse(fn(size_constraints={"resizable": False}))
        self.assertFalse(fn(size_constraints={"minimum-size": (500, 360), "maximum-size": (500, 360)}))

    def test_clamp_window_geometry_to_workarea(self):
        clamp = pvm_touch.clamp_window_geometry_to_workarea
        # Fits completely inside workarea -> untouched
        pos, sz, sz_chg, pos_chg = clamp(
            pos=(100, 80),
            client_size=(900, 650),
            workarea=(0, 0, 1920, 1128),
            frame_extents=(1, 45, 1, 1),
            min_client_size=(400, 300),
            scale=1,
        )
        self.assertEqual((pos, sz, sz_chg, pos_chg), ((100, 80), (900, 650), False, False))

        # Oversized on both axes -> shrinks to workarea minus visible chrome and pulls into workarea
        pos2, sz2, sz_chg2, pos_chg2 = clamp(
            pos=(200, 120),
            client_size=(2200, 1400),
            workarea=(0, 0, 1920, 1128),
            frame_extents=(1, 45, 1, 1),
            min_client_size=(400, 300),
            scale=1,
        )
        self.assertEqual(sz2, (1918, 1082))
        self.assertEqual(pos2, (0, 0))
        self.assertTrue(sz_chg2)
        self.assertTrue(pos_chg2)

        # Respects minimum-size floor and top-left titlebar priority
        pos3, sz3, sz_chg3, _ = clamp(
            pos=(-40, -20),
            client_size=(1400, 900),
            workarea=(0, 0, 800, 1200),
            frame_extents=(1, 40, 1, 1),
            min_client_size=(860, 300),
            scale=1,
        )
        self.assertEqual(sz3, (860, 900))
        self.assertEqual(pos3[0], 0)
        self.assertEqual(pos3[1], 0)
        self.assertTrue(sz_chg3)

        # GDK scale=2 conversion
        pos4, sz4, sz_chg4, _ = clamp(
            pos=(50, 40),
            client_size=(1400, 900),
            workarea=(0, 0, 1920, 1128),
            frame_extents=(2, 46, 2, 2),
            min_client_size=(300, 200),
            scale=2,
        )
        self.assertEqual(sz4, (958, 540))
        self.assertEqual(pos4, (0, 0))
        self.assertTrue(sz_chg4)


class CornerNcHitTestTests(unittest.TestCase):
    def test_outer_border_widens_bottom_corners(self):
        fn = pvm_touch.remap_corner_nchittest
        ext = (100, 80, 1700, 1128)
        cli = (108, 125, 1692, 1120)
        # 150% DPI -> border_span = 48px
        self.assertEqual(fn(pvm_touch.HTRIGHT, 1695, 1100, ext, cli, dpi_scale=1.5, is_touch_context=False), pvm_touch.HTBOTTOMRIGHT)
        self.assertEqual(fn(pvm_touch.HTBOTTOM, 1665, 1124, ext, cli, dpi_scale=1.5, is_touch_context=False), pvm_touch.HTBOTTOMRIGHT)
        self.assertEqual(fn(pvm_touch.HTLEFT, 104, 1100, ext, cli, dpi_scale=1.5, is_touch_context=False), pvm_touch.HTBOTTOMLEFT)
        self.assertEqual(fn(pvm_touch.HTBOTTOM, 130, 1124, ext, cli, dpi_scale=1.5, is_touch_context=False), pvm_touch.HTBOTTOMLEFT)
        # Higher along right edge stays single-axis HTRIGHT
        self.assertEqual(fn(pvm_touch.HTRIGHT, 1695, 900, ext, cli, dpi_scale=1.5, is_touch_context=False), pvm_touch.HTRIGHT)

    def test_inner_client_triangle_only_in_touch_context(self):
        fn = pvm_touch.remap_corner_nchittest
        ext = (100, 80, 1700, 1128)
        cli = (108, 125, 1692, 1120)
        # At 150% DPI: grip = 30px, diag = 39px
        # Near bottom-right inside client area: dx=10, dy=10 (sum=20 <= 39)
        self.assertEqual(fn(pvm_touch.HTCLIENT, 1682, 1110, ext, cli, dpi_scale=1.5, is_touch_context=True), pvm_touch.HTBOTTOMRIGHT)
        self.assertEqual(fn(pvm_touch.HTCLIENT, 1682, 1110, ext, cli, dpi_scale=1.5, is_touch_context=False), pvm_touch.HTCLIENT)
        # Near bottom-left inside client area: dx=8, dy=12 (sum=20 <= 39)
        self.assertEqual(fn(pvm_touch.HTCLIENT, 116, 1108, ext, cli, dpi_scale=1.5, is_touch_context=True), pvm_touch.HTBOTTOMLEFT)
        # Outside triangle stays HTCLIENT even in touch context
        self.assertEqual(fn(pvm_touch.HTCLIENT, 1665, 1095, ext, cli, dpi_scale=1.5, is_touch_context=True), pvm_touch.HTCLIENT)
        self.assertEqual(fn(pvm_touch.HTCLIENT, 900, 600, ext, cli, dpi_scale=1.5, is_touch_context=True), pvm_touch.HTCLIENT)


if __name__ == "__main__":
    unittest.main()
