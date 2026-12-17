#!/usr/bin/env python3
"""so-bg-guard — держит запущенные окна игр Steam (steam_app_*) под контролем:

  * фоновая (не в фокусе) игра: урезается CPU/IO/память через её systemd-scope
    (systemctl --user set-property), звук её потоков в PipeWire глушится,
    в окно изредка шлётся синтетическое движение мыши (анти-AFK);
  * активная игра: лимиты снимаются, звук возвращается.

Запуск: so-bg-guard [--status] [--verbose]
  --status   только показать состояние, ничего не менять
  --verbose  логировать каждое действие
"""
import argparse
import json
import os
import random
import signal
import subprocess
import sys
import time

from Xlib import X, display, protocol

CPU_QUOTA = os.environ.get("SO_BG_CPU_QUOTA", "100%")
CPU_WEIGHT = os.environ.get("SO_BG_CPU_WEIGHT", "10")
IO_WEIGHT = os.environ.get("SO_BG_IO_WEIGHT", "10")
MEMORY_HIGH = os.environ.get("SO_BG_MEMORY_HIGH", "3G")
JITTER_MIN = float(os.environ.get("SO_BG_JITTER_MIN", "30"))
JITTER_MAX = float(os.environ.get("SO_BG_JITTER_MAX", "90"))
INTERVAL = float(os.environ.get("SO_BG_INTERVAL", "2"))


def log(*a):
    print(time.strftime("%H:%M:%S"), *a, flush=True)


def find_windows(d):
    """Окна игр Steam: класс steam_app_*, размер хотя бы 640x480, на экране."""
    root = d.screen().root
    out = []
    for w in root.query_tree().children:
        try:
            cls = w.get_wm_class()
            if not cls or not any(c.startswith("steam_app_") for c in cls):
                continue
            g = w.get_geometry()
            if g.width < 640 or g.height < 480:
                continue
            if w.get_attributes().map_state != X.IsViewable:
                continue
            p = w.get_full_property(d.intern_atom("_NET_WM_PID"), X.AnyPropertyType)
            if not p:
                continue
            out.append({
                "win": w,
                "wid": w.id,
                "pid": int(p.value[0]),
                "w": g.width,
                "h": g.height,
                "ax": g.x,
                "ay": g.y,
                "title": w.get_wm_name(),
            })
        except Exception:
            continue
    return out


def focused_window_id(d):
    f = d.get_input_focus().focus
    return f.id if hasattr(f, "id") else None


def scope_of(pid):
    """systemd-user scope, в котором живёт процесс (app-steam-...scope)."""
    try:
        with open(f"/proc/{pid}/cgroup") as fh:
            for line in fh:
                parts = line.strip().split(":")
                if len(parts) == 3 and parts[2].endswith(".scope"):
                    return os.path.basename(parts[2])
    except Exception:
        pass
    return None


def audio_streams():
    """pid -> [node id] для аудио-потоков (PipeWire/PulseAudio)."""
    try:
        out = subprocess.run(["pw-dump"], capture_output=True, text=True, timeout=5)
        data = json.loads(out.stdout)
    except Exception:
        return {}
    res = {}
    for o in data:
        if o.get("type") != "PipeWire:Interface:Node":
            continue
        props = (o.get("info") or {}).get("props") or {}
        if props.get("media.class") != "Stream/Output/Audio":
            continue
        try:
            pid = int(props.get("application.process.id"))
            res.setdefault(pid, []).append(int(o["id"]))
        except Exception:
            continue
    return res


class Guard:
    def __init__(self, verbose=False):
        self.verbose = verbose
        self.scope_state = {}   # unit -> throttled (bool)
        self.mute_state = {}    # node id -> muted (bool)
        self.jitter_next = {}   # window id -> timestamp

    def set_scope(self, unit, throttle):
        if self.scope_state.get(unit) == throttle:
            return
        if throttle:
            cmd = ["systemctl", "--user", "set-property", unit,
                   f"CPUQuota={CPU_QUOTA}", f"CPUWeight={CPU_WEIGHT}",
                   f"IOWeight={IO_WEIGHT}", f"MemoryHigh={MEMORY_HIGH}"]
        else:
            cmd = ["systemctl", "--user", "set-property", unit,
                   "CPUQuota=", "CPUWeight=", "IOWeight=", "MemoryHigh="]
        r = subprocess.run(cmd, capture_output=True)
        if r.returncode == 0:
            self.scope_state[unit] = throttle
            log(unit, "THROTTLED" if throttle else "normal")

    def set_mute(self, node, mute):
        if self.mute_state.get(node) == mute:
            return
        r = subprocess.run(["wpctl", "set-mute", str(node), "1" if mute else "0"],
                           capture_output=True)
        if r.returncode == 0:
            self.mute_state[node] = mute
            log(f"audio node {node}", "MUTED" if mute else "unmuted")

    def send_jitter(self, d, g):
        w, h = g["w"], g["h"]
        x = random.randint(int(w * 0.25), int(w * 0.75))
        y = random.randint(int(h * 0.25), int(h * 0.75))
        ev = protocol.event.MotionNotify(
            detail=0, root=d.screen().root, window=g["win"],
            same_screen=1, child=X.NONE,
            root_x=g["ax"] + x, root_y=g["ay"] + y,
            event_x=x, event_y=y, state=0, time=X.CurrentTime)
        try:
            g["win"].send_event(ev, event_mask=X.PointerMotionMask, propagate=False)
            d.sync()
            if self.verbose:
                log(f"jitter -> win {g['wid']} pid {g['pid']} ({x},{y})")
        except Exception as e:
            log(f"jitter error win {g['wid']}: {e}")

    def restore_all(self):
        for unit, throttled in list(self.scope_state.items()):
            if throttled:
                self.set_scope(unit, False)
        for node, muted in list(self.mute_state.items()):
            if muted:
                self.set_mute(node, False)

    def status(self, d):
        wins = find_windows(d)
        fid = focused_window_id(d)
        streams = audio_streams()
        if not wins:
            print("окон игр Steam не найдено")
            return
        for g in wins:
            unit = scope_of(g["pid"])
            print(f"win 0x{g['wid']:x} pid={g['pid']} title={g['title']!r} "
                  f"{g['w']}x{g['h']} at +{g['ax']}+{g['ay']} "
                  f"{'ACTIVE' if g['wid'] == fid else 'background'} "
                  f"scope={unit} streams={streams.get(g['pid'], [])}")

    def tick(self, d):
        wins = find_windows(d)
        fid = focused_window_id(d)
        streams = audio_streams()
        now = time.time()
        alive_wids = set()
        alive_pids = set()
        for g in wins:
            alive_wids.add(g["wid"])
            alive_pids.add(g["pid"])
            active = g["wid"] == fid
            unit = scope_of(g["pid"])
            if unit:
                self.set_scope(unit, not active)
            for node in streams.get(g["pid"], []):
                self.set_mute(node, not active)

            nxt = self.jitter_next.get(g["wid"])
            if active:
                self.jitter_next[g["wid"]] = now + random.uniform(JITTER_MIN, JITTER_MAX)
            else:
                if nxt is None:
                    self.jitter_next[g["wid"]] = now + random.uniform(JITTER_MIN, JITTER_MAX)
                elif now >= nxt:
                    self.send_jitter(d, g)
                    self.jitter_next[g["wid"]] = now + random.uniform(JITTER_MIN, JITTER_MAX)
        for wid in list(self.jitter_next):
            if wid not in alive_wids:
                self.jitter_next.pop(wid, None)
        # подчищаем состояние умерших потоков/процессов
        for node in list(self.mute_state):
            if not any(node in v for v in streams.values()):
                self.mute_state.pop(node, None)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--status", action="store_true", help="показать состояние и выйти")
    ap.add_argument("--verbose", "-v", action="store_true")
    args = ap.parse_args()

    d = display.Display()
    guard = Guard(verbose=args.verbose)

    if args.status:
        guard.status(d)
        return

    stop = False

    def on_signal(*_):
        nonlocal stop
        stop = True

    signal.signal(signal.SIGTERM, on_signal)
    signal.signal(signal.SIGINT, on_signal)

    try:
        while not stop:
            try:
                guard.tick(d)
            except Exception as e:
                log("tick error:", e)
            time.sleep(INTERVAL)
    finally:
        guard.restore_all()


if __name__ == "__main__":
    main()
