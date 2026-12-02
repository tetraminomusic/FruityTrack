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

HEADER = b"\xf0\x7dFLM"
REQUEST = HEADER + b"Q"
REQUEST_SELECTION = HEADER + b"S"
ANSWER = HEADER + b"A"
CREDIT = HEADER + b"C"
HEX = b"0123456789abcdef"
_active = None
_pending = b""
_nonce = b""
_sequence = 0
_limit = 0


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


def _read(module, name, *args):
    return _optional(getattr(module, name, None), *args)


def _json_string(value):
    escaped = ['"']
    for char in value:
        code = ord(char)
        if char in ('"', '\\'):
            escaped.append('\\' + char)
        elif 32 <= code < 127:
            escaped.append(char)
        elif code <= 0xFFFF:
            escaped.append('\\u%04x' % code)
        else:
            code -= 0x10000
            escaped.append('\\u%04x\\u%04x' % (0xD800 + (code >> 10), 0xDC00 + (code & 0x3FF)))
    return ''.join(escaped) + '"'


def _json_value(value):
    # FL Studio's embedded interpreter does not always ship the json module.
    if isinstance(value, str):
        return _json_string(value)
    if value is True:
        return 'true'
    if value is False:
        return 'false'
    if value is None:
        return 'null'
    if isinstance(value, int) or (isinstance(value, float) and -float('inf') < value < float('inf')):
        return repr(value)
    raise TypeError('Unsupported MIDI snapshot value')


def _encode_record(record):
    return ('{' + ','.join(_json_string(key) + ':' + _json_value(value) for key, value in record.items()) + '}\n').encode('ascii')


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
        preset = _read(plugins, "getName", index, slot, midi.FPN_Preset, midi.GPN_GetCurrentPreset, slot < 0)
        count = _read(plugins, "getParamCount", *args)
        loc = {"where": where, "index": index, "slot_index": slot}
        yield dict(loc, type="plugin", name=_read(plugins, "getPluginName", *name_args),
                   display_name=_read(plugins, "getPluginName", index, slot, 1, slot < 0),
                   preset=preset or None, parameter_count=count,
                   slot_mix=_read(mixer, "getPluginMixLevel", index, slot) if slot >= 0 else None)
        if count is not None and count > 16384:
            yield dict(loc, type="notice", text="Plugin parameter count exceeds the snapshot limit.")
        for number in range(min(count or 0, 16384)):
            name = _read(plugins, "getParamName", number, *args)
            value = _read(plugins, "getParamValue", number, *args)
            display = _read(plugins, "getParamValueString", number, *args)
            if name or (value is not None and value != 0):
                yield dict(loc, type="parameter", id=number, name=name, normalized=value, display=display)
            elif number % 128 == 127:
                yield dict(loc, type="notice", parameter_scanned=number + 1)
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
    api_version = general.getVersion()
    # Before API 33, channel metadata uses the currently visible channel group.
    global_channels = api_version >= 33
    yield dict(initial, type="session", schema_version=1, midi_api=api_version,
               project_title=_read(general, "getProjectTitle"),
               channel_metadata_scope="all" if global_channels else "current_group",
               midi_port=device.getPortNumber())
    index_mode = (True,) if global_channels else ()
    for index in range(channels.channelCount(global_channels)):
        global_index = index if global_channels else channels.getChannelIndex(index)
        yield {
            "type": "channel",
            "index": global_index,
            "name": _optional(channels.getChannelName, index, *index_mode),
            "mixer_target": _optional(channels.getTargetFxTrack, index, *index_mode),
            "volume_db": _optional(channels.getChannelVolume, index, 1, *index_mode),
            "pan": _optional(channels.getChannelPan, index, *index_mode),
            "muted": _optional(channels.isChannelMuted, index, *index_mode),
            "color": _read(channels, "getChannelColor", index, *index_mode),
            "channel_type": _read(channels, "getChannelType", index, *index_mode),
        }
    # Plugin APIs have supported global indices since API 26, independently of
    # the channel metadata APIs. Query all generators even in a filtered group.
    for index in range(channels.channelCount(True)):
        yield from _plugin("channel", index)
    count = mixer.trackCount()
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
            "enabled": _read(mixer, "isTrackEnabled", index),
            "solo": _read(mixer, "isTrackSolo", index),
            "color": _read(mixer, "getTrackColor", index),
            "utility_track": index == count - 1,
        }
        for slot in range(10):
            yield from _plugin("mixer", index, slot)
        for dest in range(count - 1) if 0 < index < count - 1 else ():
            if dest != index and _optional(mixer.getRouteSendActive, index, dest):
                level = _optional(mixer.getRouteToLevel, index, dest) if hasattr(mixer, "getRouteToLevel") else None
                yield {"type": "send", "source": index, "destination": dest, "level": level}
            elif dest % 32 == 31:
                yield None
    if initial != _state() or transport.isPlaying() or transport.isRecording():
        raise RuntimeError("The project or its selection changed during the snapshot.")
    yield {"type": "complete"}


def _selection_snapshot():
    initial = _state()
    if transport.isPlaying() or transport.isRecording():
        raise RuntimeError("Stop playback and recording before taking the snapshot.")
    if initial["changed_flag"] != 0:
        raise RuntimeError("Save the current FL Studio project before taking the snapshot.")
    yield dict(initial, type="session", schema_version=1, midi_api=general.getVersion(),
               project_title=_read(general, "getProjectTitle"), midi_port=device.getPortNumber())
    if initial != _state() or transport.isPlaying() or transport.isRecording():
        raise RuntimeError("The project or its selection changed during the snapshot.")
    yield {"type": "complete"}


def OnSysEx(event):
    global _active, _pending, _nonce, _sequence, _limit
    message = event.sysex
    if message.startswith(CREDIT + _nonce) and len(message) == len(CREDIT) + len(_nonce) + 7 and message[-1] == 0xF7 and _nonce:
        event.handled = True
        grant = message[-7:-1]
        if all(byte in HEX for byte in grant):
            _limit = max(_limit, int(grant, 16))
        return
    request = message[:len(REQUEST)]
    if request not in (REQUEST, REQUEST_SELECTION) or len(message) != len(request) + 13 or message[-1] != 0xF7:
        return
    nonce = message[len(request):-1]
    if any(byte not in HEX for byte in nonce):
        return
    event.handled = True
    if not device.isAssigned():
        print("FruityTrack: no output linked to MIDI port %s." % device.getPortNumber())
        return
    _nonce, _sequence, _pending, _limit = nonce, 0, b"", 64
    _active = _snapshot() if request == REQUEST else _selection_snapshot()


def OnInit():
    print("FruityTrack MIDI bridge ready (API %s, port %s)." % (general.getVersion(), device.getPortNumber()))


def OnDeInit():
    global _active, _pending, _limit
    _active, _pending, _limit = None, b"", 0


def OnIdle():
    global _active, _pending, _sequence
    if _active is None and not _pending:
        return
    # Short bursts keep host parameter queries off the audio callback.
    for _ in range(min(12, max(0, _limit - _sequence))):
        if not _pending:
            if _active is None:
                return
            try:
                record = next(_active)
                if record is None:
                    continue
                _pending = _encode_record(record)
            except StopIteration:
                _active = None
                return
            except Exception as exc:
                _pending = _encode_record({"type": "error", "message": str(exc)[:1024]})
                _active = None
        frame, _pending = _pending[:192], _pending[192:]
        device.midiOutSysex(ANSWER + _nonce + ("%06x" % _sequence).encode("ascii") + frame + b"\xf7")
        _sequence += 1
