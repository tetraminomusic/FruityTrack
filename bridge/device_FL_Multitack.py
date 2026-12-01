# name=FL Multitack

"""Read-only snapshot of the current FL Studio project over dedicated MIDI ports."""

import arrangement
import channels
import device
import general
import midi
import mixer
import plugins
import transport
import json

HEADER = b"\xf0\x7dFLM"
REQUEST = HEADER + b"Q"
ANSWER = HEADER + b"A"
HEX = b"0123456789abcdef"
_active = None
_pending = b""
_nonce = b""
_sequence = 0


def _optional(call, *args):
    try:
        value = call(*args)
        if isinstance(value, float) and not (-float("inf") < value < float("inf")):
            return None
        if isinstance(value, str):
            return value[:1024]
        return value
    except Exception:
        return None


def _state():
    return {
        "start_tick": arrangement.selectionStart(),
        "end_tick_exclusive": arrangement.selectionEnd(),
        "ppq": general.getRecPPQ(),
        "song_mode": bool(transport.getLoopMode()),
        "changed_flag": general.getChangedFlag(),
        "position": transport.getSongPos(),
    }


def _plugin(where, index, slot=-1):
    try:
        if not (plugins.isValid(index, slot, True) if slot < 0 else plugins.isValid(index, slot)):
            return
        args = (index, slot, True) if slot < 0 else (index, slot)
        name_args = (index, slot, 0, True) if slot < 0 else (index, slot)
        preset = _optional(plugins.getName, index, slot, midi.FPN_Preset, midi.GPN_GetCurrentPreset, slot < 0)
        count = _optional(plugins.getParamCount, *args)
        loc = {"where": where, "index": index, "slot_index": slot}
        yield dict(loc, type="plugin", name=_optional(plugins.getPluginName, *name_args),
                   preset=preset or None, parameter_count=count, slot_mix=_optional(mixer.getPluginMixLevel, index, slot) if slot >= 0 and hasattr(mixer, "getPluginMixLevel") else None)
        if count is not None and count > 16384:
            yield dict(loc, type="notice", text="Plugin parameter count exceeds the snapshot limit.")
        for number in range(min(count or 0, 16384)):
            name = _optional(plugins.getParamName, number, *args)
            value = _optional(plugins.getParamValue, number, *args)
            display = _optional(plugins.getParamValueString, number, *args)
            if name or display or value is not None:
                yield dict(loc, type="parameter", id=number, name=name, normalized=value, display=display)
            else:
                yield None
    except Exception as exc:
        yield {"type": "notice", "where": where, "index": index, "slot_index": slot, "text": str(exc)}


def _snapshot():
    initial = _state()
    if transport.isPlaying() or transport.isRecording():
        raise RuntimeError("Stop playback and recording before taking the snapshot.")
    if initial["changed_flag"] != 0:
        raise RuntimeError("Save the current FL Studio project before taking the snapshot.")
    yield dict(initial, type="session", schema_version=1, midi_api=general.getVersion(),
               project_title=_optional(general.getProjectTitle))
    for index in range(channels.channelCount(True)):
        yield {
            "type": "channel",
            "index": index,
            "name": _optional(channels.getChannelName, index, True),
            "mixer_target": _optional(channels.getTargetFxTrack, index, True),
            "volume_db": _optional(channels.getChannelVolume, index, 1, True),
            "pan": _optional(channels.getChannelPan, index, True),
            "muted": _optional(channels.isChannelMuted, index, True),
        }
        yield from _plugin("channel", index)
    count = mixer.getTrackCount() + 1 if hasattr(mixer, "getTrackCount") else mixer.trackCount() - 1
    for index in range(count):
        yield {
            "type": "insert",
            "index": index,
            "name": _optional(mixer.getTrackName, index),
            "volume_db": _optional(mixer.getTrackVolume, index, 1),
            "pan": _optional(mixer.getTrackPan, index),
            "stereo_separation": _optional(mixer.getTrackStereoSep, index),
            "effects_enabled": _optional(mixer.isTrackSlotsEnabled, index),
            "muted": _optional(mixer.isTrackMuted, index),
        }
        for slot in range(10):
            yield from _plugin("mixer", index, slot)
        for dest in range(count) if index != 0 else ():
            if dest != index and _optional(mixer.getRouteSendActive, index, dest):
                level = _optional(mixer.getRouteToLevel, index, dest) if hasattr(mixer, "getRouteToLevel") else None
                yield {"type": "send", "source": index, "destination": dest, "level": level}
            elif dest % 32 == 31:
                yield None
    if initial != _state() or transport.isPlaying() or transport.isRecording():
        raise RuntimeError("The project or its selection changed during the snapshot.")
    yield {"type": "complete"}


def OnSysEx(event):
    global _active, _pending, _nonce, _sequence
    message = event.sysex
    if not message.startswith(REQUEST) or len(message) != len(REQUEST) + 13 or message[-1] != 0xF7:
        return
    nonce = message[len(REQUEST):-1]
    if any(byte not in HEX for byte in nonce):
        return
    event.handled = True
    _nonce, _sequence, _pending = nonce, 0, b""
    _active = _snapshot()


def OnIdle():
    global _active, _pending, _sequence
    if _active is None and not _pending:
        return
    # Short bursts keep host parameter queries off the audio callback.
    for _ in range(12):
        if not _pending:
            if _active is None:
                return
            try:
                record = next(_active)
            except StopIteration:
                _active = None
                return
            except Exception as exc:
                record = {"type": "error", "message": str(exc)}
                _active = None
            if record is None:
                continue
            _pending = json.dumps(record, ensure_ascii=True, separators=(",", ":"), allow_nan=False).encode("ascii") + b"\n"
        frame, _pending = _pending[:192], _pending[192:]
        device.midiOutSysex(ANSWER + _nonce + ("%06x" % _sequence).encode("ascii") + frame + b"\xf7")
        _sequence += 1
